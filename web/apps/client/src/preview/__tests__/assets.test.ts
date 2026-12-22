import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import { remoteUrls } from '../../../vite/no-remote'
import { pdfjsFiles } from '../../../vite/pdfjs'

const root = path.dirname(createRequire(import.meta.url).resolve('pdfjs-dist/package.json'))

describe('构建产物里没有外部地址', () => {
  it('找出脚本、样式、页面里的公网地址', () => {
    for (const text of [
      'a="https://cdn.jsdelivr.net/npm/pdfjs-dist/build/pdf.worker.mjs"',
      '@import url(https://fonts.googleapis.com/css2?family=Noto)',
      '<script src="//unpkg.com/vue"></script>',
      'url(//cdn.example.org/a.woff2)',
      'new WebSocket("wss://push.example.net/x")',
    ]) {
      expect(remoteUrls(text), text).toHaveLength(1)
    }
  })

  it('命名空间、说明文字、注释和本服务器的地址不算', () => {
    expect(remoteUrls('xmlns="http://www.w3.org/2000/svg" // 说明 "/pdfjs/cmaps/" `https://${host}/x` "//" + path')).toEqual([])
  })
})

describe('PDF.js 的本地资源', () => {
  it('有中文 cMap、标准字体、色彩配置和图片解码，没有执行脚本的 quickjs', () => {
    const files = pdfjsFiles(root)
    expect(files).toEqual(
      expect.arrayContaining(['cmaps/UniGB-UCS2-H.bcmap', 'cmaps/GBK-EUC-H.bcmap', 'standard_fonts/LiberationSans-Regular.ttf', 'wasm/openjpeg.wasm', 'wasm/jbig2.wasm', 'wasm/qcms_bg.wasm']),
    )
    expect(files.some((f) => f.startsWith('iccs/'))).toBe(true)
    expect(files.filter((f) => /quickjs|sandbox/i.test(f))).toEqual([])
  })

  it('用到的脚本不会执行拼出来的代码（eval、new Function）', () => {
    for (const name of ['pdf.mjs', 'pdf.worker.mjs']) {
      const code = readFileSync(path.join(root, 'legacy/build', name), 'utf8')
      // core-js 找全局对象的最后一招，浏览器里走不到，也不带任何文件内容
      const rest = code.replaceAll("Function('return this')()", '')
      expect(rest).not.toMatch(/\beval\(|\bnew Function\(|[^.\w]Function\(/)
    }
  })
})
