import { ChatService } from '../bindings/agent-team'
import { Events } from '@wailsio/runtime'
import type { ChatModelAdapter, ChatModelRunResult } from '@assistant-ui/react'

/**
 * 把 Wails 的事件流接到 assistant-ui 上。
 *
 * assistant-ui 的 ChatModelAdapter 只有一条契约：
 *
 *   run(options) 返回一个 AsyncGenerator，逐次 yield 出「到目前为止的完整内容」。
 *
 * 注意是**完整内容**而不是增量 —— 每次 yield 都要给出整条消息的当前状态，
 * 库自己负责和上一次比较、只渲染变化的部分。这一点很容易写错：
 * 如果照搬后端发来的增量文本，消息会变成「一」+「段」+「话」拼接错乱。
 *
 * 所以这里的做法是：维护一个累积字符串，每收到一段 delta 就拼进去，
 * 然后把累积结果整体 yield 出去。
 *
 * 为什么用事件而不是让 Send 直接返回：
 * 流式要求「边生成边显示」。如果 Send 返回 Promise<string>，
 * 前端只能等整段文字生成完才拿到，界面上就是一个转圈然后突然出现全文。
 * 用事件可以让每个字到达时就渲染。
 */

/** 与 Go 侧 chatservice.go 里的事件名一一对应。 */
const DELTA = 'anser:chat:delta'
const DONE = 'anser:chat:done'
const ERROR = 'anser:chat:error'

interface DeltaPayload {
  id: string
  text: string
}

interface ErrorPayload {
  id: string
  message: string
}

/**
 * 生成一轮对话的 id。
 * 只需要在单次会话内唯一，所以时间戳加随机数就够，不必引第三方库。
 */
let seq = 0
function nextId(): string {
  seq += 1
  return `run-${Date.now()}-${seq}`
}

/**
 * 从 assistant-ui 的消息列表里拼出给后端的历史。
 *
 * 后端目前只用它做上下文判断，格式简单即可。
 * 取纯文本、按角色加前缀，比把整个消息结构序列化过去更稳 ——
 * 消息里可能有附件、工具调用等字段，后端并不需要。
 */
function historyFrom(messages: readonly { role: string; content: readonly unknown[] }[]): string {
  return messages
    .map((m) => {
      const text = m.content
        .map((part) => {
          const p = part as { type?: string; text?: string }
          return p.type === 'text' && typeof p.text === 'string' ? p.text : ''
        })
        .join('')
      return text ? `${m.role}: ${text}` : ''
    })
    .filter(Boolean)
    .join('\n')
}

/**
 * 最后一条用户消息的纯文本。
 * 这就是本轮要发给模型的内容。
 */
function lastUserText(messages: readonly { role: string; content: readonly unknown[] }[]): string {
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const m = messages[i]
    if (m.role !== 'user') continue
    return m.content
      .map((part) => {
        const p = part as { type?: string; text?: string }
        return p.type === 'text' && typeof p.text === 'string' ? p.text : ''
      })
      .join('')
  }
  return ''
}

export const wailsChatAdapter: ChatModelAdapter = {
  async *run(options): AsyncGenerator<ChatModelRunResult, void> {
    const id = nextId()
    const text = lastUserText(options.messages)
    const history = historyFrom(options.messages)

    // 累积的完整回答。每次 yield 都给出它的最新状态。
    let acc = ''

    // 用一个队列承接事件：事件回调是同步的，而 generator 是异步拉取的，
    // 中间需要一层缓冲，否则两次 yield 之间到达的 delta 会丢。
    const queue: string[] = []
    let finished = false
    let failure: string | null = null
    let wake: (() => void) | null = null

    const notify = () => {
      const w = wake
      wake = null
      w?.()
    }

    const offDelta = Events.On(DELTA, (ev) => {
      const d = ev.data as DeltaPayload
      if (d.id !== id) return
      queue.push(d.text)
      notify()
    })
    const offDone = Events.On(DONE, (ev) => {
      const d = ev.data as DeltaPayload
      if (d.id !== id) return
      finished = true
      notify()
    })
    const offError = Events.On(ERROR, (ev) => {
      const d = ev.data as ErrorPayload
      if (d.id !== id) return
      failure = d.message || '模型调用失败'
      finished = true
      notify()
    })

    // 取消：assistant-ui 在用户点「停止」时 abort 这个 signal。
    // 这里要同时做两件事 —— 通知 Go 停下生成，以及让本 generator 退出。
    const onAbort = () => {
      void ChatService.Cancel(id)
      finished = true
      notify()
    }
    options.abortSignal.addEventListener('abort', onAbort)

    try {
      // 先发起请求，再进入读取循环。
      // 不 await：Send 会立刻返回，真正的数据靠事件推过来。
      void ChatService.Send(id, text, history)

      while (true) {
        // 把队列里攒下的增量一次性拼进去。
        // 逐个 yield 会让 React 每字重渲染一次，批量处理更省。
        if (queue.length > 0) {
          acc += queue.join('')
          queue.length = 0
          yield { content: [{ type: 'text', text: acc }] }
          continue
        }

        if (failure) {
          // 出错时把错误信息作为正文的一部分给出：
          // 比抛异常更好 —— 用户能看到发生了什么，而不是消息突然消失。
          throw new Error(failure)
        }

        if (finished) {
          // 收尾：把最后剩下的内容补 yield 一次，
          // 否则最后不足一批的字符会丢。
          if (acc) yield { content: [{ type: 'text', text: acc }] }
          return
        }

        // 没有新数据：挂起，等下一个事件唤醒。
        await new Promise<void>((resolve) => {
          wake = resolve
        })
      }
    } finally {
      offDelta()
      offDone()
      offError()
      options.abortSignal.removeEventListener('abort', onAbort)
    }
  },
}
