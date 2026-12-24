import { describe, expect, it } from 'vitest'
import { parseInline, parseMarkdown, type MdBlock, type MdInline } from './markdown'

/** 写成一行好比对：<b>粗</b>、<a 地址>文字</a>。 */
const inline = (list: MdInline[]): string =>
  list.map((n) => (n.t === 'text' ? n.text : n.t === 'br' ? '⏎' : n.t === 'code' ? `<code>${n.text}</code>` : n.t === 'a' ? `<a ${n.href}>${inline(n.c)}</a>` : `<${n.t}>${inline(n.c)}</${n.t}>`)).join('')
const block = (b: MdBlock): string => {
  if (b.t === 'p') return inline(b.c)
  if (b.t === 'h') return `h${b.level}(${inline(b.c)})`
  if (b.t === 'quote') return `quote(${b.c.map(block).join('|')})`
  if (b.t === 'list') return `${b.start ?? 'ul'}[${b.items.map((x) => x.map(block).join('|')).join(' ; ')}]`
  return b.t === 'code' ? `code(${b.text})` : 'hr'
}
const md = (s: string) => parseMarkdown(s).map(block).join('\n')
const il = (s: string) => inline(parseInline(s))

describe('行内', () => {
  it('粗体、斜体、行内代码、转义', () => {
    expect(il('**粗** *斜* __粗__ _斜_ ***都有*** `a*b*`')).toBe('<b>粗</b> <i>斜</i> <b>粗</b> <i>斜</i> <i><b>都有</b></i> <code>a*b*</code>')
    expect(il('**外 *里* 外**')).toBe('<b>外 <i>里</i> 外</b>')
    expect(il('\\*不是\\* \\[a](https://a.cn) \\d')).toBe('*不是* [a](<a https://a.cn/>https://a.cn</a>) \\d')
    expect(il('`` a`b `` 和 `没有结束')).toBe('<code>a`b</code> 和 `没有结束')
  })

  it('挨着中文和标点也认；词中间的下划线、两边有空格的星号不认', () => {
    expect(il('**[已恢复]**数据库**“重要”**内容')).toBe('<b>[已恢复]</b>数据库<b>“重要”</b>内容')
    expect(il('user_id_no 2 * 3 * 4 **没有结束 a** b')).toBe('user_id_no 2 * 3 * 4 <b>没有结束 a</b> b')
    expect(il('**没有结束')).toBe('**没有结束')
    // 和 CommonMark 一样，配最近的一个；长度加起来是 3 的倍数的不配
    expect(il('*a **b*')).toBe('<i>a **b</i>')
    expect(il('***a* b** ***a** b* **a *b*** *a **b***')).toBe('<b><i>a</i> b</b> <i><b>a</b> b</i> <b>a <i>b</i></b> <i>a <b>b</b></i>')
    expect(il('****')).toBe('****')
    expect(il('****a****')).toBe('****a****')
    expect(il('a_b_ c')).toBe('a_b_ c')
    expect(il('** a**')).toBe('** a**')
  })

  it('_ 挨着汉字、字母、数字不认：带下划线的文件名不变', () => {
    for (const raw of ['报表_2026_终稿.xlsx', '备份_数据库_每日.sh', '这是__重点__内容，_注意_一下']) expect(il(raw)).toBe(raw)
    expect(il('状态：__严重__，请处理')).toBe('状态：<b>严重</b>，请处理')
  })

  it('文件名、路径里的 * 不当成斜体；正常的强调照样认', () => {
    for (const raw of ['a*.log 和 b*.log', '*.log、*.txt', '/var/*/log、/opt/*/log', 'count(*) 和 sum(*)', 'src/**/*.ts 和 lib/**/*.ts', 'app*-1.log app*-2.log', '*.log 和 app*']) expect(il(raw)).toBe(raw)
    expect(il('*斜*. **.NET 8** **-5%** *a*.log')).toBe('<i>斜</i>. <b>.NET 8</b> <b>-5%</b> <i>a</i>.log')
  })

  it('粗体里的文件名、路径：* 原样留着，粗体照样有', () => {
    for (const s of ['请勿删除 /data/*.log 文件', '清理 a*.log', 'count(*) 超过 100', '变化 *-5* 元', '清理 *-old* 目录', '2*3=6']) expect(il(`**${s}**`)).toBe(`<b>${s}</b>`)
    expect(il('**/var/*/log** 已满')).toBe('<b>/var/*/log</b> 已满')
    expect(il('**注意：*重要*。** 后')).toBe('<b>注意：<i>重要</i>。</b> 后')
  })

  it('链接只有 http、https；其他地址照原样写出来', () => {
    expect(il('[查看**日志**](https://ci.example.local/job/483 "说明")')).toBe('<a https://ci.example.local/job/483>查看<b>日志</b></a>')
    expect(il('[a](https://x.cn/w_(b)) [](https://x.cn)')).toBe('<a https://x.cn/w_(b)>a</a> <a https://x.cn/>https://x.cn/</a>')
    for (const bad of ['[a](javascript:alert(1))', '[a](JavaScript:alert(1))', '[a](data:text/html,x)', '[a](/notices/1)', '[a](file:///c:/x)', '[a] (b)', '[a](', '[a']) expect(il(bad)).toBe(bad)
  })

  it('直接写的网址能点，句末标点不算；链接不套链接', () => {
    expect(il('见 https://a.cn/x_y_z?q=1。**https://b.cn/**（<https://c.cn/a*b*>）(https://d.cn).')).toBe(
      '见 <a https://a.cn/x_y_z?q=1>https://a.cn/x_y_z?q=1</a>。<b><a https://b.cn/>https://b.cn/</a></b>（<a https://c.cn/a*b*>https://c.cn/a*b*</a>）(<a https://d.cn/>https://d.cn</a>).',
    )
    expect(il('[https://a.cn](https://b.cn/)')).toBe('<a https://b.cn/>https://a.cn</a>')
    expect(il('[外 [里](https://a.cn/) 外](https://b.cn/)')).toBe('[外 <a https://a.cn/>里</a> 外](https://b.cn/)')
    // 括号成对的留着；表格的 |、用来配对的 _ 不算
    expect(il('（见 https://a.cn/x_(1)）(https://a.cn/y_(2)). https://a.cn/z)))')).toBe(
      '（见 <a https://a.cn/x_(1)>https://a.cn/x_(1)</a>）(<a https://a.cn/y_(2)>https://a.cn/y_(2)</a>). <a https://a.cn/z>https://a.cn/z</a>)))',
    )
    expect(il('|https://a.cn/x|100|')).toBe('|<a https://a.cn/x>https://a.cn/x</a>|100|')
    expect(il('__https://a.cn/x__ _https://a.cn/x_。https://a.cn/x_')).toBe('<b><a https://a.cn/x>https://a.cn/x</a></b> <i><a https://a.cn/x>https://a.cn/x</a></i>。<a https://a.cn/x_>https://a.cn/x_</a>')
    expect(il('https:// http:x hello')).toBe('https:// http:x hello')
    // 不合法的整段当文字，后面的写法照样认
    expect(il('https://%https://% https://a.cn/x[说明](https://b.cn/) https://[说明](https://b.cn/)')).toBe(
      'https://%https://% <a https://a.cn/x>https://a.cn/x</a><a https://b.cn/>说明</a> https://<a https://b.cn/>说明</a>',
    )
    // 粗体和链接交叉着写：先配上的算，剩下的是文字
    expect(il('**a [b** c](https://a.cn/)')).toBe('<b>a [b</b> c](<a https://a.cn/>https://a.cn/</a>)')
  })

  it('图片、HTML、删除线按原文字', () => {
    for (const raw of ['![图*a*](https://a.cn/x.png)', '<img src=x onerror=alert(1)>', '<script>alert(1)</script>', '<font color="info">绿</font>', '~~删~~', 'a&lt;b']) expect(il(raw)).toBe(raw)
    expect(il('[![图](https://a.cn/x.png)](https://b.cn/)')).toBe('<a https://b.cn/>![图](https://a.cn/x.png)</a>')
  })
})

describe('分块', () => {
  it('标题、分隔线、段落；换行就是换行', () => {
    expect(md('# 一 #\n###### 六\n#七\n####### 八\n\n第一行  \r\n  第二行\n---\n* * *')).toBe('h1(一)\nh6(六)\n#七⏎####### 八\n第一行⏎第二行\nhr\nhr')
  })

  it('引用：连着的几行是一块，可以套', () => {
    expect(md('**[已恢复]** 磁盘\n> 主机：db-01\n>当前：71%\n> > 里层\n后面')).toBe('<b>[已恢复]</b> 磁盘\nquote(主机：db-01⏎当前：71%|quote(里层))\n后面')
  })

  it('列表：有序、无序、缩进 2 格或 4 格的下一级、隔了空行仍是一个', () => {
    expect(md('- a\n- b\n  - c\n    - d\n- e')).toBe('ul[a ; b|ul[c|ul[d]] ; e]')
    expect(md('1. a\n    - b\n\n2. c\n\n   第二段\n\n3) d')).toBe('1[a|ul[b] ; c|第二段]\n3[d]')
    expect(md('步骤：\n1. a\n2. b\n说明')).toBe('步骤：\n1[a ; b]\n说明')
    expect(md('计划\n2026. 1 月开始')).toBe('计划⏎2026. 1 月开始')
    expect(md('- a\n\n\n b')).toBe('ul[a]\nb')
    expect(md('- a\n    - b\n      - c')).toBe('ul[a|ul[b|ul[c]]]')
    expect(md('- a\n   b\n   ```\n   c\n   ```')).toBe('ul[a⏎b|code(c)]')
    expect(md('1. 看\n   ```sh\n   ls\n     -l\n   ```\n2. 完')).toBe('1[看|code(ls\n  -l) ; 完]')
  })

  it('代码块里什么都不解析；没写结束的到末尾', () => {
    expect(md('```js\n# a\n**b** <i>\n\n- c\n```\n后面')).toBe('code(# a\n**b** <i>\n\n- c)\n后面')
    expect(md('~~~\n```\n~~~~')).toBe('code(```)')
    expect(md('```\n还没写完')).toBe('code(还没写完)')
  })

  it('``` 后面不像语言名的是代码的第一行，不丢；这样写的结尾不换行也认', () => {
    expect(md('备份失败：\n```ERROR 1045: 第一行\n  第二行```\n请处理')).toBe('备份失败：\ncode(ERROR 1045: 第一行\n  第二行)\n请处理')
    expect(md('```mysqldump: Got error 2002\n第二行\n```\n后面')).toBe('code(mysqldump: Got error 2002\n第二行)\n后面')
    expect(md('~~~删~~~\n后面')).toBe('code(删)\n后面')
    // 一行 JSON 是内容，不是 {.sh} 这样的属性
    expect(md('告警：\n```{"level":"error","msg":"disk full"}\n```\n请处理')).toBe('告警：\ncode({"level":"error","msg":"disk full"})\n请处理')
    expect(md('```{"level":"error"}\n{"level":"warn"}```\n请处理')).toBe('code({"level":"error"}\n{"level":"warn"})\n请处理')
    for (const lang of ['{1,3}', 'c++', 'objective-c', 'js {1,3} title="a b"', '{.sh}', 'python title=a.py']) expect(md(`\`\`\` ${lang}\nx\`\`\`\n\`\`\``), lang).toBe('code(x```)')
  })

  it('表格按原文字，一行一行显示', () => {
    expect(md('| a | b |\n| --- | --- |\n| 1 | 2 |')).toBe('| a | b |⏎| --- | --- |⏎| 1 | 2 |')
  })

  it('空的、只有空白的没有内容', () => expect([md(''), md(' \n\t\n')]).toEqual(['', '']))
})

it('不合法的网址里写了转义：反斜杠不显示，后面的标点按普通文字', () => {
  expect(il('打开 https://\\<your-domain\\>/admin')).toBe('打开 https://<your-domain>/admin')
  expect(il('把 https://\\*.example.com 加进白名单')).toBe('把 https://*.example.com 加进白名单')
  expect(il('访问 http://ip:port/api/v1/user\\_info 查看')).toBe('访问 http://ip:port/api/v1/user_info 查看')
  expect(il('http://ip:port/\\*a 和 b*')).toBe('http://ip:port/*a 和 b*')
  expect(il('http://ip:port/\\\\*a*')).toBe('http://ip:port/\\<i>a</i>')
  expect(il('_x http://ip:port/a\\_ y_')).toBe('<i>x http://ip:port/a_ y</i>')
  expect(il('[管理后台](http://ip:port/user\\_info)')).toBe('[管理后台](http://ip:port/user_info)')
  expect(parseInline('[文档](https://a.cn/user\\_guide)')).toEqual([{ t: 'a', href: 'https://a.cn/user_guide', c: [{ t: 'text', text: '文档' }] }])
})

it('能点的网址里写了转义：显示和链接都不带反斜杠', () => {
  const guide = '<a https://a.cn/user_guide>https://a.cn/user_guide</a>'
  expect(il('见 https://a.cn/user\\_guide。')).toBe(`见 ${guide}。`)
  expect(il('见 <https://a.cn/user\\_guide> 一节')).toBe(`见 ${guide} 一节`)
  expect(il('_见 https://a.cn/user\\_guide_')).toBe(`<i>见 ${guide}</i>`)
  // 直接写的遇到 * 就结束，反斜杠不留在地址里
  expect(il('https://a.cn/x\\*y')).toBe('<a https://a.cn/x>https://a.cn/x</a>*y')
  // 转义前面的标点、多出来的 ) 也不算网址的一部分
  const x = '<a https://a.cn/x>https://a.cn/x</a>'
  expect(il('(见 https://a.cn/x)\\*')).toBe(`(见 ${x})*`)
  expect(il('https://a.cn/x.\\*注')).toBe(`${x}.*注`)
  expect(il('https://a.cn/x,\\[1\\]')).toBe(`${x},[1]`)
  expect(il('https://a.cn/x)\\"')).toBe(`${x})"`)
  expect(il('https://a.cn/x\\.\\*')).toBe(`${x}.*`)
  expect(il('https://a.cn/x\\)\\*')).toBe(`${x})*`)
  expect(il('https://a.cn/x_(1)\\*')).toBe('<a https://a.cn/x_(1)>https://a.cn/x_(1)</a>*')
  expect(il('<https://a.cn/x\\*y>')).toBe('<a https://a.cn/x*y>https://a.cn/x*y</a>')
  expect(il('<https://a.cn/x\\>')).toBe('<<a https://a.cn/x>https://a.cn/x</a>>')
  expect(il('[a](https://a.cn/x\\)y) 完')).toBe('<a https://a.cn/x)y>a</a> 完')
  expect(il('[a](https://a.cn/x\\\\) 完')).toBe('<a https://a.cn/x/>a</a> 完')
  expect(il('[a](https://a.cn/x_(1)) 完')).toBe('<a https://a.cn/x_(1)>a</a> 完')
  expect(il('[a](javascript\\:alert(1))')).not.toContain('<a')
})

it('粗体里的路径含 **：整句是粗体，路径原样', () => {
  for (const s of ['请勿删除 src/**/*.ts 文件', 'src/**/*.ts', '备份 /data/**/*.log，勿动', '/api/**/admin']) expect(il(`**${s}** 已改`)).toBe(`<b>${s}</b> 已改`)
  expect(il('**清理 logs/** 目录')).toBe('<b>清理 logs/</b> 目录')
})

it('前面没配上对的 [、* 再多，后面正常写的也照样认', () => {
  expect(il(`${'['.repeat(40)}[a](https://a.cn/)`)).toBe(`${'['.repeat(40)}<a https://a.cn/>a</a>`)
  expect(il(`${'*a '.repeat(40)}**b**`)).toBe(`${'*a '.repeat(40)}<b>b</b>`)
})

it('故意写得很怪的长内容：很快处理完，嵌套有上限', () => {
  const depth = (list: Array<MdBlock | MdInline>): number =>
    Math.max(0, ...list.map((n) => 1 + ('items' in n ? Math.max(...n.items.map(depth)) : 'c' in n ? depth(n.c) : 0)))
  const N = 20_000
  expect(depth(parseInline(`${'*a '.repeat(3000)}${'b* '.repeat(3000)}`))).toBeLessThan(80)
  for (const text of ['` ' + 'a '.repeat(N) + 'b`', '~'.repeat(N * 2) + '`', `# ${' '.repeat(N * 2)}\u2028x`, '```' + 'a=b '.repeat(N) + '{', '```' + '{'.repeat(N), `- a${'\n'.repeat(N * 10)}  b`, `https://a.cn/${')'.repeat(N * 2)}`, `https://a.cn/x${'.\\'.repeat(N * 5)}`, `https://a.cn/x${'\\'.repeat(N * 5)}`]) {
    const t0 = performance.now()
    parseMarkdown(text)
    expect(performance.now() - t0, text.slice(0, 8)).toBeLessThan(200)
  }
  for (const unit of ['*a ', '*a', '**a_', '_a* ', '[', '![', '[a](', '[a](b ', '[a](\\(', '[a](\\\\', '](', '`', '`a``', '<https://', 'https://', 'https://%', 'https://\\', 'http://ip:port/\\*', '**a/**/', 'http://[', '(((', '\\', '> ', '>', '`a`` ', '- ', '- + ', '1. ', '# ', '***a', '[*a](https://a.cn)', '"', '- a\n  ', '\n', '~~~\n', '  ']) {
    const long = unit.repeat(Math.ceil(N / unit.length))
    for (const text of [long, `[x](${long}`, `**${long}**`]) {
      const t0 = performance.now()
      expect(depth(parseMarkdown(text))).toBeLessThan(80)
      expect(performance.now() - t0, unit).toBeLessThan(500)
    }
  }
})
