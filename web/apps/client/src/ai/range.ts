/** 问文件库指定的空间：后来没有权限的不能再带，接口会整个拒绝（ai.md「知识库问答」的 space_ids）。 */
import { loadSpaces, spaces } from '../files/state'

export const NO_SPACE_LEFT = '原来指定的空间已经没有权限，请选好检索范围再问一次'

const has = (id: number): boolean => spaces.value.some((s) => s.id === id)

/** 其中还有权限的。有不认识的先重新取一次空间列表，没取到就照原样，由接口判断。 */
export async function allowedSpaces(ids: number[]): Promise<number[]> {
  return ids.every(has) || !(await loadSpaces()) ? ids : ids.filter(has)
}

/** 提问没被接受：可能是刚没有了权限，取过的空间列表重新取，下次就知道去掉哪个。 */
export function recheckSpaces(): void {
  if (spaces.value.length) void loadSpaces()
}
