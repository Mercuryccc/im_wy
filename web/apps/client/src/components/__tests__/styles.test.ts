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
