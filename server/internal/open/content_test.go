package open

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// 应用能发的每一种内容填到最大，编码后也不超过一条消息的上限 256 KB（messages.md「大小上限」）。
func TestContentFitsMessage(t *testing.T) {
	x := func(n int) string { return strings.Repeat("<", n) } // 编码后每个 6 字节，没有比它更长的
	url := "https://a.example/" + strings.Repeat("&", 2048-len("https://a.example/"))
	for kind, c := range map[string]any{
		protocol.MsgKindText:     protocol.TextContent{Text: x(textMax)},
		protocol.MsgKindMarkdown: protocol.MarkdownContent{Title: x(titleMax), Text: x(textMax)},
		protocol.MsgKindLink:     protocol.LinkContent{Title: x(titleMax), Desc: x(linkDescMax), URL: url},
		protocol.MsgKindCard: protocol.CardContent{Title: x(titleMax), Status: &protocol.CardStatus{Text: x(cardStatusMax), Tone: protocol.ToneOK},
			Fields:  slices.Repeat([]protocol.CardField{{Label: x(cardLabelMax), Value: x(cardValueMax)}}, cardFieldsMax),
			Buttons: slices.Repeat([]protocol.CardButton{{Text: x(cardButtonMax), URL: url}}, cardButtonsMax)},
	} {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]string{}
		content, _ := checkContent(kind, raw, fields)
		b, err := json.Marshal(content)
		if len(fields) > 0 || err != nil || len(b) < 1000 || len(b) > 256<<10 {
			t.Errorf("%s：%v，编码后 %d 字节，%v", kind, fields, len(b), err)
		}
	}
}
