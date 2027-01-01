import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'
import '@fontsource-variable/geist'

/* Component stylesheets live in src/styles and are imported through the
   bundler; public/style.css is served as-is by Vite, so an @import there cannot
   reach files outside public/. Crew UI is no longer rendered, so its stylesheet
   is kept on disk but not loaded; shared bits it used to own live in shared-ui.css. */
import './styles/shared-ui.css'
import './styles/tailwind.css'
import './styles/chat-shell.css'
import './styles/canvas.css'
import '@videojs/react/video/skin.css'

/* Design token mapping for Arc components. Must load after the stylesheets
   above. The variables it references (--panel / --text / --line, etc.) are
   defined by public/style.css; CSS variable resolution is independent of
   declaration order, so it works from anywhere. It is placed last only to
   make "this is the final override layer" more obvious. */
import './components/arc/arc-tokens.css'

/* Local adaptation for Arc morph-select: border radius and line height align
   with the settings page. Depends on variables in arc-tokens.css, so it must
   come after it. */
import './styles/arc-select.css'

ReactDOM.createRoot(document.getElementById('root') as HTMLElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
)
