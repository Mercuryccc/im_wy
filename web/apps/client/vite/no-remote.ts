/**
 * 构建检查：产物里不能有指向公网资源的地址（局域网里可能没有外网，也不能把访问记录交给第三方）。
 * 逐个找出脚本、样式和页面里的 http(s) 地址，主机不在下面的名单里就让构建失败。
 */
import type { Plugin } from 'vite'

/** 只作为名字或说明文字出现、不会去请求的主机。 */
const TEXT_ONLY = new Set([
  // XML 命名空间
  'www.w3.org',
  'www.xfa.org',
  'ns.adobe.com',
  // 报错和许可说明里的文档地址
  'vuejs.org',
  'element-plus.org',
  'github.com',
  'www.apache.org',
  // core-js、pdf.js 检测浏览器能力时用来试解析的假地址
  'a',
  'x',
  'foo.bar',
  'example.com',
])

/** 产物里不该出现的地址；没有时返回空数组。 */
export function remoteUrls(text: string): string[] {
  const out = new Set<string>()
  for (const [url, host] of text.matchAll(/(?:https?|wss?):\/\/([a-z0-9][a-z0-9.-]*)[^\s"'`)<>\\]*/gi)) {
    if (!TEXT_ONLY.has(host!.toLowerCase())) out.add(url)
  }
  // 省略协议的写法：src="//cdn…"、url(//cdn…)、import("//cdn…")
  for (const [, url] of text.matchAll(/["'`(](\/\/[a-z0-9-]+(?:\.[a-z0-9-]+)+\/[^\s"'`)<>\\]*)/gi)) out.add(url!)
  return [...out]
}

export function noRemoteUrls(): Plugin {
  return {
    name: 'im-no-remote-urls',
    apply: 'build',
    enforce: 'post',
    generateBundle(_, bundle) {
      const found: string[] = []
      for (const item of Object.values(bundle)) {
        if (item.type === 'asset' && !/\.(m?js|css|html|json|svg)$/.test(item.fileName)) continue
        const body = item.type === 'chunk' ? item.code : typeof item.source === 'string' ? item.source : new TextDecoder().decode(item.source)
        found.push(...remoteUrls(body).map((url) => `${item.fileName}：${url}`))
      }
      if (found.length) this.error(`构建产物里有外部地址，资源要打包在本地：\n${found.join('\n')}`)
    },
  }
}
