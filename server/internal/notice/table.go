package notice

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// maxColumns 是一张表格算上跨列、跨行后最多多少列，和前端 web/apps/client/src/notices/body.ts 一致，改了要两边一起改。
const maxColumns = 100

var spanAttrs = regexp.MustCompile(` (?:col|row)span="\d+"`)

// limitTables 去掉列数太多的表格的全部跨列、跨行，格子和文字都留着；嵌套的表格各算各的。只限单个单元格不够：上面各行
// 跨下来的会把后面的往右挤，列数越来越多，浏览器排版很久。body 是净化过的，没有要改的原样返回。
func limitTables(body string) string {
	if !spanAttrs.MatchString(body) {
		return body
	}
	nodes, err := html.ParseFragment(strings.NewReader(body), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil { // 套得太深等，浏览器怎么排说不准
		return spanAttrs.ReplaceAllString(body, "")
	}
	changed := false
	for _, root := range nodes {
		for n := range tables(root) {
			groups := rowGroups(n)
			if !slices.ContainsFunc(groups, tooWide) {
				continue
			}
			changed = true
			for _, rows := range groups {
				for _, cell := range slices.Concat(rows...) {
					cell.Attr = slices.DeleteFunc(cell.Attr, func(a html.Attribute) bool { return a.Key == "colspan" || a.Key == "rowspan" })
				}
			}
		}
	}
	if !changed {
		return body
	}
	var b strings.Builder
	for _, root := range nodes {
		_ = html.Render(&b, root) // 写进内存不会出错，净化后也没有写不出来的节点
	}
	return b.String()
}

func tables(root *html.Node) func(func(*html.Node) bool) {
	return func(yield func(*html.Node) bool) {
		if root.DataAtom == atom.Table && !yield(root) {
			return
		}
		for n := range root.Descendants() {
			if n.DataAtom == atom.Table && !yield(n) {
				return
			}
		}
	}
}

// rowGroups 按 thead、tbody 分组返回一张表各行的单元格。解析器会补上没写的 tbody，表格里只剩这样的结构。
func rowGroups(table *html.Node) (groups [][][]*html.Node) {
	for group := range table.ChildNodes() {
		var rows [][]*html.Node
		for row := range group.ChildNodes() {
			if row.DataAtom != atom.Tr {
				continue
			}
			var cells []*html.Node
			for cell := range row.ChildNodes() {
				if cell.DataAtom == atom.Td || cell.DataAtom == atom.Th {
					cells = append(cells, cell)
				}
			}
			rows = append(rows, cells)
		}
		groups = append(groups, rows)
	}
	return groups
}

// tooWide 按 HTML 的占位规则逐行算一组里每格落在第几列；跨行不出本组，所以每组从空的开始算。
func tooWide(rows [][]*html.Node) bool {
	var held [maxColumns]int // 每一列还被上面的单元格占着几行
	for _, cells := range rows {
		col := 0
		for _, cell := range cells {
			for col < maxColumns && held[col] > 0 {
				col++
			}
			end, down := col+span(cell, "colspan"), span(cell, "rowspan")
			if end > maxColumns {
				return true
			}
			for ; col < end; col++ {
				held[col] = max(held[col], down)
			}
		}
		for c := range held {
			held[c] = max(0, held[c]-1)
		}
	}
	return false
}

func span(cell *html.Node, key string) int {
	for _, a := range cell.Attr {
		if n, err := strconv.Atoi(a.Val); a.Key == key && err == nil {
			return n
		}
	}
	return 1
}
