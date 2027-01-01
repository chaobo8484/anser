package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// webNetworkProxyActive is set when WebView2 was launched with the local HTTP
// proxy switches. In that mode iframes load real upstream URLs so sites see
// their real origin (Google OAuth, service workers, same-origin checks, etc.),
// and this file's MITM proxy strips only framing headers and injects a tiny
// canvas bridge into HTML pages.

var webMitmCertOnce sync.Once
var webMitmCertValue tls.Certificate
var webMitmTransportOnce sync.Once
var webMitmTransportClient *http.Transport

func webMitmCertificate() tls.Certificate {
	webMitmCertOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return
		}
		serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
		serial, err := rand.Int(rand.Reader, serialLimit)
		if err != nil {
			serial = big.NewInt(1)
		}
		template := x509.Certificate{
			SerialNumber: serial,
			Subject: pkix.Name{
				CommonName:   "Anser Local Web Proxy",
				Organization: []string{"Anser"},
			},
			NotBefore:             time.Now().Add(-24 * time.Hour),
			NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			BasicConstraintsValid: true,
			DNSNames:              []string{"*"},
			IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
		if err != nil {
			return
		}
		webMitmCertValue = tls.Certificate{
			Certificate: [][]byte{der},
			PrivateKey:  key,
		}
	})
	return webMitmCertValue
}

func webMitmTransport() *http.Transport {
	webMitmTransportOnce.Do(func() {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.ForceAttemptHTTP2 = true
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		transport.MaxIdleConns = 128
		transport.MaxIdleConnsPerHost = 16
		transport.MaxConnsPerHost = 0
		transport.IdleConnTimeout = 90 * time.Second
		webMitmTransportClient = transport
	})
	return webMitmTransportClient
}

func isLocalProxyHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

type webMitmNotifyConn struct {
	net.Conn
	done chan struct{}
	once *sync.Once
}

func (c *webMitmNotifyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		close(c.done)
	})
	return err
}

type webMitmSingleListener struct {
	conn     net.Conn
	accepted bool
	done     chan struct{}
	once     sync.Once
}

func newWebMitmSingleListener(conn net.Conn) *webMitmSingleListener {
	return &webMitmSingleListener{conn: conn, done: make(chan struct{})}
}

func (l *webMitmSingleListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return &webMitmNotifyConn{Conn: l.conn, done: l.done, once: &l.once}, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *webMitmSingleListener) Close() error {
	l.once.Do(func() {
		close(l.done)
	})
	return nil
}

func (l *webMitmSingleListener) Addr() net.Addr {
	return l.conn.LocalAddr()
}

// handleWebMitmConnect accepts an HTTP CONNECT tunnel, terminates TLS with a
// local certificate (WebView2 is launched with --ignore-certificate-errors),
// and serves the inner HTTPS requests through the reverse proxy handler.
func handleWebMitmConnect(w http.ResponseWriter, r *http.Request) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy hijack unavailable", http.StatusInternalServerError)
		return
	}
	clientConn, clientRW, err := hijacker.Hijack()
	if err != nil {
		return
	}
	targetHost := strings.TrimSpace(r.Host)
	if targetHost == "" {
		targetHost = strings.TrimSpace(r.URL.Host)
	}
	hostOnly := targetHost
	if h, _, splitErr := net.SplitHostPort(targetHost); splitErr == nil {
		hostOnly = h
	}
	if !strings.Contains(targetHost, ":") {
		targetHost += ":443"
	}
	if _, err := clientRW.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = clientConn.Close()
		return
	}
	if err := clientRW.Flush(); err != nil {
		_ = clientConn.Close()
		return
	}
	if isLocalProxyHostname(hostOnly) {
		upConn, dialErr := net.DialTimeout("tcp", targetHost, 10*time.Second)
		if dialErr != nil {
			_ = clientConn.Close()
			return
		}
		go func() {
			_, _ = io.Copy(upConn, clientRW.Reader)
			_ = upConn.Close()
		}()
		go func() {
			_, _ = io.Copy(clientConn, upConn)
			_ = clientConn.Close()
		}()
		return
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{webMitmCertificate()},
		NextProtos:   []string{"http/1.1"},
		MinVersion:   tls.VersionTLS12,
	}
	tlsConn := tls.Server(clientConn, cfg)
	hsCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = tlsConn.HandshakeContext(hsCtx)
	cancel()
	if err != nil {
		_ = tlsConn.Close()
		return
	}
	_ = tlsConn.SetDeadline(time.Time{})
	fallbackHost := targetHost
	handler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		webMitmProxyRequest(rw, req, "https", fallbackHost)
	})
	go func() {
		ln := newWebMitmSingleListener(tlsConn)
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 30 * time.Second,
		}
		_ = srv.Serve(ln)
	}()
}

func handleWebMitmAbsoluteProxy(w http.ResponseWriter, r *http.Request) {
	webMitmProxyRequest(w, r, r.URL.Scheme, r.URL.Host)
}

func webMitmProxyRequest(w http.ResponseWriter, r *http.Request, fallbackScheme, fallbackHost string) {
	if isWebSocketUpgrade(r) {
		handleWebMitmWebSocket(w, r, fallbackScheme, fallbackHost)
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	if outReq.URL.Scheme == "" || outReq.URL.Scheme == "http" && fallbackScheme == "https" {
		outReq.URL.Scheme = fallbackScheme
	}
	if outReq.URL.Scheme == "" {
		outReq.URL.Scheme = "https"
	}
	if outReq.URL.Host == "" {
		outReq.URL.Host = r.Host
		if outReq.URL.Host == "" {
			outReq.URL.Host = fallbackHost
		}
	}
	if outReq.Host == "" {
		outReq.Host = outReq.URL.Host
	}
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")
	htmlNav := isDocumentNavigationRequest(r) &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead)
	if htmlNav {
		outReq.Header.Set("Accept-Encoding", "identity")
	}
	resp, err := webMitmTransport().RoundTrip(outReq)
	if err != nil {
		if htmlNav {
			http.Error(w, "upstream request failed", http.StatusBadGateway)
		} else {
			http.Error(w, "upstream request failed", http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close()
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	contentEncoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	modifyHTML := htmlNav && r.Method != http.MethodHead &&
		strings.Contains(contentType, "text/html") &&
		(contentEncoding == "" || contentEncoding == "identity")
	for key, values := range resp.Header {
		lower := strings.ToLower(key)
		switch lower {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailer", "transfer-encoding", "upgrade",
			"x-frame-options", "content-security-policy", "content-security-policy-report-only":
			continue
		}
		if modifyHTML && (lower == "content-length" || lower == "content-encoding" || lower == "etag" || lower == "last-modified") {
			continue
		}
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if modifyHTML {
		streamMitmHTML(w, resp.Body)
		return
	}
	copyProxyBody(w, resp.Body)
}

func streamMitmHTML(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	const maxHead = 256 << 10
	var head strings.Builder
	buf := make([]byte, 32<<10)
	eof := false
	foundClose := false
	for head.Len() < maxHead {
		n, err := body.Read(buf)
		if n > 0 {
			head.WriteString(string(buf[:n]))
			lower := asciiLower(head.String())
			if idx := strings.Index(lower, "</head"); idx >= 0 {
				if gt := strings.IndexByte(lower[idx:], '>'); gt >= 0 {
					foundClose = true
					break
				}
			}
		}
		if err != nil {
			eof = true
			break
		}
	}
	htmlText := proxyMetaCSRe.ReplaceAllString(head.String(), "")
	lower := asciiLower(htmlText)
	insertAt := -1
	if foundClose {
		if idx := strings.Index(lower, "</head"); idx >= 0 {
			insertAt = idx
		}
	}
	if insertAt < 0 {
		if idx := strings.Index(lower, "<head"); idx >= 0 {
			if gt := strings.IndexByte(lower[idx:], '>'); gt >= 0 {
				insertAt = idx + gt + 1
			}
		}
	}
	if insertAt < 0 {
		insertAt = 0
	}
	out := htmlText[:insertAt] + mitmBridgeTag + htmlText[insertAt:]
	_, _ = io.WriteString(w, out)
	if flusher != nil {
		flusher.Flush()
	}
	if !eof {
		copyProxyBody(w, body)
	}
}

func handleWebMitmWebSocket(w http.ResponseWriter, r *http.Request, fallbackScheme, fallbackHost string) {
	scheme := fallbackScheme
	if scheme == "" {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	if host == "" {
		host = fallbackHost
	}
	upstream := &url.URL{Scheme: scheme, Host: host}
	upConn, err := dialUpstreamRaw(r.Context(), upstream)
	if err != nil {
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	outReq := &http.Request{
		Method: r.Method,
		URL: &url.URL{
			Path:     r.URL.Path,
			RawPath:  r.URL.RawPath,
			RawQuery: r.URL.RawQuery,
		},
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     r.Header.Clone(),
		Host:       host,
	}
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")
	outReq.Header.Set("Connection", "Upgrade")
	outReq.Header.Set("Upgrade", "websocket")
	if err := outReq.Write(upConn); err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	upReader := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(upReader, outReq)
	if err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream websocket failed", http.StatusBadGateway)
		return
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		for key, values := range resp.Header {
			lower := strings.ToLower(key)
			if lower == "connection" || lower == "keep-alive" || lower == "transfer-encoding" || lower == "content-length" {
				continue
			}
			for _, v := range values {
				w.Header().Add(key, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		copyProxyBody(w, resp.Body)
		_ = resp.Body.Close()
		_ = upConn.Close()
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "websocket hijack unavailable", http.StatusInternalServerError)
		return
	}
	clientConn, clientRW, err := hijacker.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	var head strings.Builder
	head.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	for key, values := range resp.Header {
		if strings.EqualFold(key, "content-length") || strings.EqualFold(key, "transfer-encoding") {
			continue
		}
		for _, v := range values {
			head.WriteString(key)
			head.WriteString(": ")
			head.WriteString(v)
			head.WriteString("\r\n")
		}
	}
	head.WriteString("\r\n")
	if _, err := clientRW.WriteString(head.String()); err != nil {
		_ = clientConn.Close()
		_ = upConn.Close()
		return
	}
	_ = clientRW.Flush()
	_ = clientConn.SetDeadline(time.Time{})
	_ = upConn.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, clientRW.Reader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upReader)
		done <- struct{}{}
	}()
	<-done
	_ = clientConn.Close()
	_ = upConn.Close()
}

// mitmBridgeTag is injected into MITM-served HTML documents. It deliberately
// does not rewrite URLs, cookies, fetch or XHR — the page keeps its real origin
// and native browser behaviour — and only reports navigation state and forwards
// canvas-level shortcuts/freeze requests.
var mitmBridgeTag = "<script>" + mitmBridgeScript + "</script>"

const mitmBridgeScript = `(function(){try{
if(window.__anserMitmBridge)return;window.__anserMitmBridge=1;
var post=function(m){try{if(window.parent!==window)window.parent.postMessage(m,"*")}catch(e){}};
function favicon(){try{var l=document.querySelector('link[rel~="icon"][href],link[rel="shortcut icon"][href],link[rel="apple-touch-icon"][href]');if(!l)return "";return new URL(l.getAttribute("href"),location.href).href}catch(e){return ""}}
var lastU="",lastT="",lastF="";
function report(force){try{var u=location.href,t=document.title||"",f=favicon();if(!force&&u===lastU&&t===lastT&&f===lastF)return;lastU=u;lastT=t;lastF=f;post({type:"anser-web-navigate",url:u,title:t,favicon:f,loaded:true})}catch(e){}}
function reportMeta(){try{var u=location.href,t=document.title||"",f=favicon();if(u===lastU&&t===lastT&&f===lastF)return;lastU=u;lastT=t;lastF=f;post({type:"anser-web-meta",title:t,favicon:f});post({type:"anser-web-navigate",url:u,title:t,favicon:f,loaded:true})}catch(e){}}
post({type:"anser-web-bridge-ready"});
report(true);
window.addEventListener("load",function(){report(true)});
window.addEventListener("pageshow",function(){report(true)});
window.addEventListener("popstate",function(){report(false)});
window.addEventListener("hashchange",function(){report(false)});
try{var hp=history.pushState;history.pushState=function(){var r=hp.apply(this,arguments);report(false);return r};var hr=history.replaceState;history.replaceState=function(){var r=hr.apply(this,arguments);report(false);return r}}catch(e){}
try{var td=Object.getOwnPropertyDescriptor(Document.prototype,"title");if(td&&td.set){Object.defineProperty(Document.prototype,"title",{configurable:true,enumerable:td.enumerable,get:td.get,set:function(v){td.set.call(this,v);try{reportMeta()}catch(e){}}})}}catch(e){}
try{if(document.head){new MutationObserver(function(){reportMeta()}).observe(document.head,{childList:true,subtree:true,attributes:true,attributeFilter:["href","rel"]})}}catch(e){}
setInterval(function(){reportMeta()},1500);
window.addEventListener("click",function(ev){
  try{
    var a=ev.target&&ev.target.closest?ev.target.closest("a[href]"):null;
    if(!a)return;
    var href=a.getAttribute("href");
    if(!href||/^(javascript|mailto|tel):/i.test(href))return;
    var target=String(a.getAttribute("target")||a.target||"").toLowerCase();
    if(target==="_blank"||ev.ctrlKey||ev.metaKey||ev.button===1){
      var u=new URL(href,location.href);
      if(u.protocol==="http:"||u.protocol==="https:"){
        ev.preventDefault();
        ev.stopPropagation();
        post({type:"anser-web-open-tab",url:u.href});
      }
    }
  }catch(e){}
},true);
try{
  var nativeOpen=window.open;
  window.open=function(url,name){
    try{
      if(url){
        var u=new URL(url,location.href);
        if(u.protocol==="http:"||u.protocol==="https:"){
          post({type:"anser-web-open-tab",url:u.href});
          return null;
        }
      }
    }catch(e){}
    return nativeOpen?nativeOpen.apply(window,arguments):null;
  };
}catch(e){}
document.addEventListener("keydown",function(ev){
  try{
    if(ev.key==="F12"||ev.code==="F12"){
      ev.preventDefault();
      post({type:"anser-web-hotkey",action:"open-devtools"});
      return;
    }
    if((ev.ctrlKey||ev.metaKey)&&!ev.altKey&&!ev.shiftKey&&String(ev.key||"").toLowerCase()==="d"){
      var t=ev.target;
      if(t&&t.closest&&t.closest('input,textarea,[contenteditable="true"]'))return;
      ev.preventDefault();
      post({type:"anser-web-hotkey",action:"delete-node"});
    }
  }catch(e){}
},true);
var frozen=false,rafQ=[],rafNext=0,origRaf=window.requestAnimationFrame.bind(window),origCaf=window.cancelAnimationFrame.bind(window);
window.requestAnimationFrame=function(cb){if(!frozen)return origRaf(cb);var id=-(++rafNext);rafQ.push({id:id,cb:cb});return id};
window.cancelAnimationFrame=function(id){if(id<0){rafQ=rafQ.filter(function(x){return x.id!==id});return}return origCaf(id)};
var pausedMedia=[],pausedAnim=[],frozenStyle=document.createElement("style");
frozenStyle.textContent="html.anser-mitm-frozen *,html.anser-mitm-frozen *::before,html.anser-mitm-frozen *::after{animation-play-state:paused!important;transition:none!important}";
try{(document.head||document.documentElement).appendChild(frozenStyle)}catch(e){}
function setFrozen(v){try{v=!!v;if(v===frozen)return;frozen=v;if(v){document.documentElement.classList.add("anser-mitm-frozen");try{if(document.getAnimations){var an=document.getAnimations();for(var i=0;i<an.length;i++){try{if(an[i].playState==="running"){pausedAnim.push(an[i]);an[i].pause()}}catch(e){}}}}catch(e){}var ms=document.querySelectorAll("video,audio");for(var j=0;j<ms.length;j++){try{if(!ms[j].paused){pausedMedia.push(ms[j]);ms[j].pause()}}catch(e){}}}else{document.documentElement.classList.remove("anser-mitm-frozen");var pa=pausedAnim;pausedAnim=[];for(var k=0;k<pa.length;k++){try{pa[k].play()}catch(e){}}var pm=pausedMedia;pausedMedia=[];for(var m=0;m<pm.length;m++){try{pm[m].play().catch(function(){})}catch(e){}}var q=rafQ;rafQ=[];for(var r=0;r<q.length;r++){origRaf(q[r].cb)}}}catch(e){}}
window.addEventListener("message",function(e){
  try{
    if(e.source!==window.parent||!e.data||typeof e.data!=="object")return;
    if(e.data.type==="anser-web-sleep"){
      setFrozen(!!e.data.frozen);
    }else if(e.data.type==="anser-web-cmd"){
      var cmd=e.data.cmd;
      if(cmd==="back")history.back();
      else if(cmd==="forward")history.forward();
      else if(cmd==="reload")location.reload();
      else if(cmd==="stop")window.stop();
    }
  }catch(e){}
});
}catch(e){}})();`
