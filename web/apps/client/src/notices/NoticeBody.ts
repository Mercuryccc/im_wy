/** 公告正文：过滤规则见 body.ts。样式在 body.css。点本服务器的文件库、公告链接在页面内打开。 */
import { defineComponent, h, computed } from 'vue'
import { openLink } from '../files/links'
import { renderBody } from './body'
import './body.css'

export default defineComponent({
  name: 'NoticeBody',
  props: { html: { type: String, required: true } },
  setup(props) {
    const nodes = computed(() => () => renderBody(props.html))
    const onClick = (e: MouseEvent) => {
      const a = (e.target as Element | null)?.closest?.('a')
      const href = a?.getAttribute('href')
      if (href) openLink(e, href)
    }
    return () => h('div', { class: 'abody', onClick, onAuxclick: onClick }, nodes.value())
  },
})
