package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// 对话服务：给前端的 assistant-ui 提供模型调用。
//
// 这里是一个本地演示实现 —— 它不调用任何外部模型，而是按关键词返回
// 一段预设回答，并逐字符「流式」吐出来。这样做有两个目的：
//
//  1. 把链路的形状定下来：前端 → Go → 逐块回传 → 前端渲染。
//     接真实模型时只需替换 runModel 的内部，接口不用动。
//  2. 让界面可以被完整验证：流式、取消、错误三种状态都能在本地复现，
//     不依赖网络和 API key。
//
// 事件协议（前后端约定的最小契约）：
//
//	anser:chat:delta   { "id": "...", "text": "..." }   一段增量文本
//	anser:chat:done    { "id": "..." }                  本轮结束
//	anser:chat:error   { "id": "...", "message": "..." } 出错
//
// id 是每轮对话的标识，前端据此过滤掉已经取消的轮次。

// ChatService 处理一轮对话。
type ChatService struct {
	mu sync.Mutex
	// cancel 记录正在进行的轮次，用于中断。
	// 键是轮次 id，值是关闭该 channel 即可停止的取消信号。
	cancel map[string]chan struct{}
}

func NewChatService() *ChatService {
	return &ChatService{cancel: make(map[string]chan struct{})}
}

// ChatDelta 是一段增量文本。
type ChatDelta struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// ChatError 是一轮对话的失败信息。
type ChatError struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// Send 开始一轮对话。
//
// 参数用简单类型而不是结构体，是因为 Wails 的绑定生成对结构体参数
// 支持不如基本类型稳；三个字符串足够表达当前需要。
//
// 返回值为空：真正的数据通过事件回传。这样前端可以在流式过程中
// 逐块更新，而不是等整段回答生成完。
func (c *ChatService) Send(id string, text string, history string) {
	c.mu.Lock()
	stop := make(chan struct{})
	c.cancel[id] = stop
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.cancel, id)
			c.mu.Unlock()
		}()

		reply := demoReply(text, history)

		// 逐字符发出去，模拟流式。
		// 按 rune 切分而不是字节：中文是多字节的，按字节切会切碎字符。
		runes := []rune(reply)
		for i := 0; i < len(runes); i++ {
			select {
			case <-stop:
				// 被取消：安静退出，不发 done。
				// 前端已经把这一轮标记为中止，收到 done 反而会误以为成功了。
				return
			case <-time.After(18 * time.Millisecond):
			}

			// 每 3 个字符发一次，减少事件数量；
			// 每次只发一个字会让 IPC 成为瓶颈。
			if i%3 != 0 {
				continue
			}
			end := i + 3
			if end > len(runes) {
				end = len(runes)
			}
			emitChatEvent("anser:chat:delta", ChatDelta{ID: id, Text: string(runes[i:end])})
		}

		emitChatEvent("anser:chat:done", ChatDelta{ID: id})
	}()
}

// Cancel 中断一轮对话。
func (c *ChatService) Cancel(id string) {
	c.mu.Lock()
	stop, ok := c.cancel[id]
	c.mu.Unlock()
	if ok {
		close(stop)
	}
}

// demoReply 按关键词挑一段回答。
// 没有命中就回一段通用说明，避免空响应让人以为坏了。
func demoReply(text string, history string) string {
	q := strings.ToLower(strings.TrimSpace(text))

	switch {
	case containsAny(q, "你好", "hi", "hello", "嗨"):
		return "你好。我是 Anser 的对话助手。当前接的是本地演示模型，回答是预设的 —— 链路本身是完整的，换成真实模型只需替换 Go 侧的 runModel。"

	case containsAny(q, "crew", "代理", "agent"):
		return "Crew 视图里的每个节点就是一个代理。主控在顶部，它派生的子代理并排在下面，卡片之间的连线表示任务交接。" +
			"状态有五种：运行中、待处理、失败、已完成、空闲。切换器里那三个小圆点就是当前项目里运行中 / 待处理 / 失败的数量。"

	case containsAny(q, "主题", "theme", "深色", "dark"):
		return "主题有三档：浅色、深色、跟随系统。默认是跟随系统 —— 系统已经是深色时，应用不会开出一块刺眼的白底。" +
			"这个值存在 localStorage，和语言、字号放在一起。"

	case containsAny(q, "窗口", "window", "大小", "尺寸"):
		return "窗口的尺寸和位置存在用户配置目录下的 window.json，关闭时写入。下次启动会回到上次的样子，" +
			"包括最大化状态。如果保存的位置落在已拔掉的显示器上，会退回居中，避免窗口跑到看不见的地方。"

	case containsAny(q, "设置", "settings"):
		return "设置分类折叠在侧边栏底部的「设置」项里：通用、代理、快捷键、关于。" +
			"侧边栏收起时，分类会从顶部标签条的「设置」向下弹出，不会因为收起而找不到入口。"

	case containsAny(q, "流式", "stream", "速度"):
		return "现在这段文字是通过 Go 侧的逐字符事件推过来的，不是一次性返回。你看到它一点点长出来，说明" +
			"anser:chat:delta 事件在正常工作。"

	default:
		// 通用回答里带上用户的问题，证明消息确实传到了后端。
		if len([]rune(text)) > 40 {
			text = string([]rune(text)[:40]) + "…"
		}
		return fmt.Sprintf("收到：「%s」。\n\n这是一个本地演示回答。当前没有接入真实模型，"+
			"所以不管问什么都会回到这里 —— 但它走的是和真实模型完全相同的链路："+
			"前端把消息发给 Go，Go 通过事件逐块回传，前端渲染成流式文本。\n\n"+
			"接入真实模型时，只需要替换 Go 侧 demoReply 的调用，接口和事件协议都不用动。", text)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
