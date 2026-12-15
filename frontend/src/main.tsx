import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'

/* The component stylesheets live in src/styles, so they have to be imported
   through the bundler: public/style.css is served as-is by Vite and an @import
   inside it cannot reach outside public/. These four are scoped to their own
   prefixes (.crew- / .ctxm- / .afg- / .flow-line-), so they cannot collide with
   the app's own styles. The seven primitives carry their CSS inside the .tsx
   files and inject it at runtime, so they need no import here. */
import './styles/crew.css'
import './styles/flow-line.css'
import './styles/context-map.css'
import './styles/agent-flame-graph.css'
import './styles/chat.css'
import './styles/tailwind.css'
import './styles/chat-shell.css'
import './styles/newrun.css'

/* Arc 组件的设计 token 映射。必须在这几个样式之后加载，
   它引用的 --panel / --text / --line 等变量由 public/style.css 定义，
   而 CSS 变量的解析与声明顺序无关，所以放在哪里都能生效；
   放最后只是为了让「这是最后一层覆盖」这件事更明显。 */
import './components/arc/arc-tokens.css'

/* Arc morph-select 的本地适配：圆角、行高与设置页对齐。
   依赖 arc-tokens.css 里的变量，所以必须排在它之后。 */
import './styles/arc-select.css'

ReactDOM.createRoot(document.getElementById('root') as HTMLElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
)
