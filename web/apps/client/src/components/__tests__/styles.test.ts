// @vitest-environment node
import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, it } from 'vitest'

const src = path.resolve(import.meta.dirname, '../..')

it('菜单自己的类名（class="menu xx"）不和公共样式里的撞名：撞了高度、对齐会被改掉', () => {
  const css = ['base', 'frame'].map((f) => readFileSync(path.join(src, `styles/${f}.css`), 'utf8')).join('\n')
  const names = (readdirSync(src, { recursive: true }) as string[])
    .filter((f) => f.endsWith('.vue'))
    .flatMap((f) => [...readFileSync(path.join(src, f), 'utf8').matchAll(/class="menu ([\w -]+)"/g)].flatMap((m) => m[1]!.split(' ')))
  expect(names).toContain('cm')
  expect(names.filter((n) => new RegExp(`(^|[,}\\s])(button)?\\.${n}(?![\\w-])`, 'm').test(css))).toEqual([])
})

it('界面上的文字用“”，不用「」：注释里引用文档标题的不算', () => {
  const bad = (readdirSync(src, { recursive: true }) as string[])
    .filter((f) => /\.(vue|ts)$/.test(f) && !f.includes('__tests__'))
    .flatMap((f) => {
      const code = readFileSync(path.join(src, f), 'utf8').replace(/\/\*[\s\S]*?\*\/|<!--[\s\S]*?-->|(^|\s)\/\/.*/g, '')
      return /[「」]/.test(code) ? [f] : []
    })
  expect(bad).toEqual([])
})

it('组件里的样式不盖掉公共样式的选中状态：scoped 的 .ri、button.cli 比 .ri[aria-current] 优先', () => {
  const css = ['base', 'frame'].map((f) => readFileSync(path.join(src, `styles/${f}.css`), 'utf8')).join('\n')
  const states = new Set([...css.matchAll(/\.([\w-]+)\[aria-(?:current|selected|pressed|checked)/g)].map((m) => m[1]!))
  expect(states).toContain('ri')
  const bad = (readdirSync(src, { recursive: true }) as string[])
    .filter((f) => f.endsWith('.vue'))
    .flatMap((f) => {
      const style = readFileSync(path.join(src, f), 'utf8').split('<style scoped>')[1] ?? ''
      return [...style.matchAll(/^(?:button)?\.([\w-]+) \{([^}]*)\}/gm)]
        .filter(([, name, body]) => states.has(name!) && /^\s*(background|color|font|font-weight):/m.test(body!))
        .map(([rule]) => `${f}: ${rule.split(' {')[0]}`)
    })
  expect(bad).toEqual([])
})
