// jsdom 没有实现 matchMedia，补一个最小桩（固定为浅色）：带深浅色按钮的页面挂载时要用。
// 声明了 node 环境的测试没有 window，跳过。
if (typeof window !== 'undefined') {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }),
  })
}
