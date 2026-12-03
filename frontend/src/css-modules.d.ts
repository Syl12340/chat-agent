declare module '*.module.css' {
  const classes: Readonly<Record<string, string>>
  export default classes
}

declare module '/vendor/katex/katex.mjs' {
  const katex: {
    render: (tex: string, element: HTMLElement, options?: Record<string, unknown>) => void
  }
  export default katex
}
declare const __CA_RELEASE__: string
