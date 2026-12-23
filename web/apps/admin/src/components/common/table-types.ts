/** AdminTable 的列定义（prop 缺省渲染文本；slot 为 true 时用 `cell-{prop}` 插槽）。 */
export interface ColumnDef {
  prop: string
  label: string
  width?: number
  minWidth?: number
  align?: 'left' | 'center' | 'right'
  fixed?: 'left' | 'right'
  tooltip?: boolean
  slot?: boolean
}
