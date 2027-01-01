package main

import "github.com/wailsapp/wails/v3/pkg/application"

// appRef is the global application handle used by background goroutines to emit events.
//
// Why it is needed: the streaming loop in ChatService.Send runs in its own goroutine,
// where *application.App is not available (the service instance is created in main()
// and handed to Wails). Storing app here from main() is the standard way to emit
// events from the background in Wails v3.
var appRef *application.App

// gateway is the global HTTP gateway handle.
//
// It lives here so main() can shut it down on exit, and so the frontend can query
// the address (through a CrewService method). nil means it was not started.
var gateway *Gateway

// eventSink is a test double.
//
// The key metric for streaming is "when does each delta leave the Go process", which
// can only be observed at emitChatEvent -- tests have no Wails app, appRef is nil, and
// events would be silently dropped. An overridable sink lets tests timestamp every delta.
//
// In production this is always nil, and Wails broadcasts directly.
var eventSink func(name string, data any)

// emitChatEvent broadcasts an event to the frontend.
// Event names correspond one-to-one with constants in the frontend chat-runtime.ts.
func emitChatEvent(name string, data any) {
	if eventSink != nil {
		eventSink(name, data)
		return
	}
	if appRef == nil {
		return
	}
	// Emit returns whether a hook cancelled the event; we do not care here.
	appRef.Event.Emit(name, data)
}
