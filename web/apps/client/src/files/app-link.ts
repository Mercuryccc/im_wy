import { parseAppLink } from '@im/core'
import { serverUrl } from '../desktop/external'

/**
 * 本服务器的文件库、公告地址。AI 生成的内容里只有这些能点：回答的依据可能是别人写的文件，外部地址不一定可信。
 * 不放在 links.ts：那里要引入文件库和公告的状态，消息组件只需要判断。
 */
export const isAppLink = (href: string): boolean => !!parseAppLink(href, serverUrl('/'))
