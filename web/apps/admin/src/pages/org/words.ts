/** 检索的关键词最多多少字，和搜索接口的一样：关键词放在地址里，太长的服务端不收。 */
const WORDS_MAX = 100

export const tooLong = (q: string): boolean => [...q.trim()].length > WORDS_MAX
export const TOO_LONG = `最多 ${WORDS_MAX} 字`
