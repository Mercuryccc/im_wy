/**
 * 把 PDF.js 运行时要取的资源放进构建产物，由本服务器提供，不从公网加载：
 * 中文等 PDF 用的 cMap、没有嵌入字体时用的标准字体、印刷色彩配置，以及解 JPEG 2000 / JBIG2 图片和颜色转换的 wasm。
 * 地址里带版本号，升级后不会用到旧缓存。执行 PDF 里脚本的 quickjs 不放进来。
 */
import { createReadStream, readFileSync, readdirSync } from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import type { Plugin } from 'vite'

const DIRS = ['cmaps', 'standard_fonts', 'iccs', 'wasm']

/** 要提供的文件（相对包目录）。 */
export function pdfjsFiles(root: string): string[] {
  return DIRS.flatMap((dir) =>
    readdirSync(path.join(root, dir))
      .filter((name) => !/quickjs/i.test(name))
      .map((name) => `${dir}/${name}`),
  )
}

export function pdfjsAssets(root = path.dirname(createRequire(import.meta.url).resolve('pdfjs-dist/package.json'))): Plugin {
  const { version } = JSON.parse(readFileSync(path.join(root, 'package.json'), 'utf8')) as { version: string }
  const prefix = `pdfjs/${version}/`
  const files = pdfjsFiles(root)
  return {
    name: 'im-pdfjs-assets',
    generateBundle() {
      for (const name of files) this.emitFile({ type: 'asset', fileName: prefix + name, source: readFileSync(path.join(root, name)) })
    },
    configureServer(server) {
      const known = new Set(files)
      server.middlewares.use(`/${prefix}`, (req, res, next) => {
        const name = (req.url ?? '').replace(/^\//, '').replace(/\?.*$/, '')
        if (!known.has(name)) return next()
        const type = name.endsWith('.js') ? 'text/javascript' : name.endsWith('.wasm') ? 'application/wasm' : 'application/octet-stream'
        res.setHeader('Content-Type', type)
        createReadStream(path.join(root, name)).pipe(res)
      })
    },
  }
}
