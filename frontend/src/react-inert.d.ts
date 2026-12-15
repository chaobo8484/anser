import 'react'

/**
 * React 18 的类型定义里没有 `inert`，React 19 才内置。
 *
 * Arc 的 morph-select 用它让关闭状态的列表不参与焦点和读屏：
 * 这是 inert 的标准用途，运行时浏览器（Chromium 158）完全支持，
 * 只是类型定义滞后。这里补上声明，避免把组件源码改成
 * `aria-hidden` 或 `tabIndex={-1}` 的降级写法 ——
 * 那会丢失 inert 对整棵子树的屏蔽效果。
 */
declare module 'react' {
  interface HTMLAttributes<T> {
    inert?: '' | boolean | undefined
  }
}
