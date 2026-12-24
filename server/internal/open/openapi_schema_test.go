package open

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// 由协议结构生成 OpenAPI 的 schema：字段和类型取自结构，说明取自注释，长度和数量上限取自本包的常量。

// FileUploadRequest 是上传文件的表单。协议结构里没有它，只在这里描述。
type FileUploadRequest struct {
	File string `json:"file"`
	Name string `json:"name,omitempty"`
}

// contents 是应用能发的消息类型和内容。
var contents = []struct {
	kind string
	v    any
}{{"text", protocol.TextContent{}}, {"markdown", protocol.MarkdownContent{}}, {"link", protocol.LinkContent{}},
	{"image", protocol.ImageContent{}}, {"file", protocol.FileContent{}}, {"card", protocol.CardContent{}}}

// onlyFields 是和客户端共用、但应用只能用其中几个字段的结构。
var onlyFields = map[string][]string{"TextContent": {"text"}, "ImageContent": {"file", "width", "height"}, "FileContent": {"file"}, "FileRef": {"id"}}

// extra 是协议结构里看不出来的限制，键是“结构.字段”；desc 换掉注释里的说明，optional 表示可以不填。
var extra = map[string]object{
	"OpenSendRequest.request_id": {{"minLength", 1}, {"maxLength", 64}, {"pattern", "^[A-Za-z0-9._:-]+$"}},
	"OpenSendRequest.kind":       {{"enum", kinds()}, {"desc", "消息类型。"}},
	"OpenSendRequest.content":    {{"desc", "消息内容，结构随 kind：text 用 TextContent，markdown 用 MarkdownContent，其余类推。"}},
	"OpenReceiver.type":          {{"enum", list{protocol.OpenReceiverUser, protocol.OpenReceiverGroup}}, {"desc", "接收方类型：user 发给个人，group 发给群。"}},
	"OpenResolveRequest.id_type": {{"enum", list{protocol.OpenIDTypeEmployeeNo, protocol.OpenIDTypeMobile, protocol.OpenIDTypeEmail}}, {"desc", "标识类型：工号、手机号或邮箱。"}},
	"OpenResolveRequest.values":  {{"minItems", 1}, {"maxItems", resolveMax}},
	"OpenDept.sort":              {{"desc", "同级排序，小的在前。"}},
	"FileUploadRequest.file":     {{"format", "binary"}, {"desc", "文件内容。"}},
	"FileUploadRequest.name":     {{"maxLength", 255}, {"desc", "文件名；不填时用表单里文件自带的名字。"}},

	"TextContent.text":     {{"minLength", 1}, {"maxLength", textMax}, {"desc", "正文，按纯文本显示。"}},
	"MarkdownContent.text": {{"minLength", 1}, {"maxLength", textMax}}, "MarkdownContent.title": {{"maxLength", titleMax}},
	"LinkContent.title":  {{"minLength", 1}, {"maxLength", titleMax}},
	"LinkContent.desc":   {{"maxLength", linkDescMax}},
	"LinkContent.url":    {{"format", "uri"}, {"maxLength", urlMax}, {"desc", "点击后打开的地址，只允许 http 和 https。"}},
	"ImageContent.file":  {{"desc", "图片文件：JPG、PNG、GIF、WebP 或 BMP。"}},
	"ImageContent.width": {{"optional", true}, {"desc", "原图宽，像素；不填时由服务端从图片读出。"}}, "ImageContent.height": {{"optional", true}, {"desc", "原图高，像素；不填时由服务端从图片读出。"}},
	"FileRef.id":          {{"desc", "上传文件得到的 file_id，必须是本应用上传的。"}},
	"CardContent.title":   {{"minLength", 1}, {"maxLength", titleMax}},
	"CardContent.fields":  {{"maxItems", cardFieldsMax}},
	"CardContent.buttons": {{"maxItems", cardButtonsMax}, {"desc", "按钮，点击后打开链接。"}},
	"CardStatus.text":     {{"minLength", 1}, {"maxLength", cardStatusMax}}, "CardStatus.tone": {{"enum", list{"ok", "warn", "bad", "info", "neutral"}}},
	"CardField.label": {{"minLength", 1}, {"maxLength", cardLabelMax}}, "CardField.value": {{"optional", true}, {"maxLength", cardValueMax}},
	"CardButton.text": {{"minLength", 1}, {"maxLength", cardButtonMax}}, "CardButton.url": {{"format", "uri"}, {"maxLength", urlMax}, {"desc", "点击后打开的地址，只允许 http 和 https。"}},
}

func kinds() (out list) {
	for _, c := range contents {
		out = append(out, c.kind)
	}
	return out
}

// spec 是生成过程：收集用到的结构和它们的说明。
type spec struct {
	comments map[string]string // “结构.字段”（Go 名）→ 注释
	schemas  map[string]object
	used     map[string]bool // extra 里用到了的键
}

func newSpec(t *testing.T) *spec {
	return &spec{comments: loadComments(t), schemas: map[string]object{}, used: map[string]bool{}}
}

// ref 引用一个结构，第一次用到时生成它的描述。
func (s *spec) ref(t reflect.Type) object {
	name := schemaName(t)
	if s.schemas[name] == nil {
		s.schemas[name] = object{} // 先占位
		s.schemas[name] = s.schema(t)
	}
	return object{{"$ref", "#/components/schemas/" + name}}
}

func schemaName(t reflect.Type) string { return strings.TrimPrefix(t.Name(), "Open") }

// typeOf 是一个字段的类型。
func (s *spec) typeOf(t reflect.Type) object {
	switch {
	case t == reflect.TypeFor[time.Time]():
		return object{{"type", "string"}, {"format", "date-time"}}
	case t.Kind() == reflect.Pointer:
		return s.typeOf(t.Elem())
	case t.Kind() == reflect.Struct:
		return s.ref(t)
	case t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8:
		return object{{"type", "array"}, {"items", s.typeOf(t.Elem())}}
	case t.Kind() == reflect.Slice: // json.RawMessage：消息内容
		var any list
		for _, c := range contents {
			any = append(any, s.ref(reflect.TypeOf(c.v)))
		}
		return object{{"anyOf", any}}
	case t.Kind() == reflect.Int64:
		return object{{"type", "integer"}, {"format", "int64"}}
	case t.Kind() == reflect.Int:
		return object{{"type", "integer"}}
	case t.Kind() == reflect.Bool:
		return object{{"type", "boolean"}}
	}
	return object{{"type", "string"}}
}

// property 是一个字段的描述，以及是不是一定有。
func (s *spec) property(t reflect.Type, f reflect.StructField, name string) (prop object, required bool) {
	prop, required = s.typeOf(f.Type), !strings.Contains(f.Tag.Get("json"), "omitempty")
	desc := s.comments[t.Name()+"."+f.Name]
	if f.Type.Kind() == reflect.Pointer && required {
		prop = append(prop, kvPair{"nullable", true})
	}
	s.used[t.Name()+"."+name] = true
	for _, p := range extra[t.Name()+"."+name] {
		switch p.k {
		case "desc":
			desc = p.v.(string)
		case "optional":
			required = false
		default:
			prop = append(prop, p)
		}
	}
	if desc != "" {
		if prop[0].k == "$ref" { // OpenAPI 3.0 里和 $ref 并列的内容不起作用
			prop = object{{"allOf", list{prop}}}
		}
		prop = append(prop, kvPair{"description", desc})
	}
	return prop, required
}

func (s *spec) schema(t reflect.Type) object {
	var props object
	var required list
	only := onlyFields[t.Name()]
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if only != nil && !slices.Contains(only, name) {
			continue
		}
		prop, must := s.property(t, f, name)
		props = append(props, kvPair{name, prop})
		if must {
			required = append(required, name)
		}
	}
	out := object{{"type", "object"}}
	if len(required) > 0 {
		out = append(out, kvPair{"required", required})
	}
	return append(out, kvPair{"properties", props})
}

// loadComments 读协议结构的注释，去掉开头的名字：“AppID 是应用 ID（凭证）。”→“应用 ID（凭证）。”。
func loadComments(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, file := range []string{"open.go", "message.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), "../protocol/"+file, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			typ, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if st, ok := typ.Type.(*ast.StructType); ok {
				for _, field := range st.Fields.List {
					if len(field.Names) > 0 {
						name := field.Names[0].Name
						text := strings.ReplaceAll(strings.TrimSpace(field.Doc.Text()), "\n", "")
						out[typ.Name.Name+"."+name] = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text, name+" "), "是"))
					}
				}
			}
			return false
		})
	}
	return out
}

func TestSchema(t *testing.T) {
	s := newSpec(t)
	s.ref(reflect.TypeFor[protocol.OpenSendRequest]())
	s.ref(reflect.TypeFor[protocol.OpenDept]())
	show := func(name string) string {
		var b strings.Builder
		writeYAML(&b, object{{name, s.schemas[name]}}, 0)
		return b.String()
	}
	for name, want := range map[string]string{
		"CardStatus": `CardStatus:
  type: object
  required: [text, tone]
  properties:
    text: {type: string, minLength: 1, maxLength: 8, description: "标签文字。"}
    tone: {type: string, enum: [ok, warn, bad, info, neutral], description: "状态色：ok、warn、bad、info、neutral。"}
`,
		"Dept": `Dept:
  type: object
  required: [id, name, parent_id, sort]
  properties:
    id: {type: integer, format: int64, description: "部门 ID。"}
    name: {type: string, description: "部门名称。"}
    parent_id: {type: integer, format: int64, nullable: true, description: "上级部门 ID，顶级部门为 null；上级不在返回列表里时调用方按顶级处理。"}
    sort: {type: integer, description: "同级排序，小的在前。"}
`,
	} {
		if got := show(name); got != want {
			t.Errorf("%s =\n%s应为\n%s", name, got, want)
		}
	}
	if got := show("SendRequest"); !strings.Contains(got, "- "+flow(object{{"$ref", "#/components/schemas/CardContent"}})) || !strings.Contains(got, `pattern: "^[A-Za-z0-9._:-]+$"`) {
		t.Errorf("发消息的请求 =\n%s", got)
	}
	if got, want := flow(s.schemas["TextContent"]), `{type: object, required: [text], properties: {text: {type: string, minLength: 1, maxLength: 5000, description: "正文，按纯文本显示。"}}}`; got != want {
		t.Errorf("一行的写法 = %s", got)
	}
	if got, want := flow(object{{"200", list{"no", "a: b", "/files/{id}", 3, true, "说\"明\"\n"}}}), `{"200": ["no", "a: b", "/files/{id}", 3, true, "说\"明\"\n"]}`; got != want {
		t.Errorf("容易读错的文字要加引号：%s", got)
	}
}
