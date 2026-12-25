package search

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	long := strings.Repeat("甲", 420) + "。" + strings.Repeat("乙", 300)
	for _, c := range []struct {
		name, text string
		sheet      bool
		want       []chunk
	}{
		{"文本没有页码，换行留着", "一、 总则\r\n\r\n  二、\t值班\n", false, []chunk{{Text: "一、 总则\n二、 值班"}}},
		{"PDF 的换行：挨着中文的去掉，英文之间换成空格", "锅炉\n房每周\n巡检\nplan\nB\n\f\f第三页\f", false, []chunk{{1, "锅炉房每周巡检plan B"}, {3, "第三页"}}},
		{"表格的格子分开", "部门\n人数\n信息中心\n12\f", true, []chunk{{1, "部门 人数 信息中心 12"}}},
		{"在句子结尾断开，前后重叠", long, false, []chunk{{Text: strings.Repeat("甲", 420) + "。"}, {Text: strings.Repeat("甲", 49) + "。" + strings.Repeat("乙", 300)}}},
		{"没有句子结尾的按长度断", strings.Repeat("丙", 501), false, []chunk{{Text: strings.Repeat("丙", 500)}, {Text: strings.Repeat("丙", 51)}}},
		{"空的", " \n\f \f", false, nil},
	} {
		if got := split(c.text, c.sheet); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %q", c.name, got)
		}
	}
	if n := len(split(strings.Repeat("一\f", chunksMax+5), false)); n != chunksMax {
		t.Errorf("片段 %d 个，应封顶", n)
	}
}
