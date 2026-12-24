package open

import (
	"flag"
	"maps"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 开放接口的 OpenAPI 3 描述 open/openapi.yaml 由这里生成：字段取自协议结构，字段说明取自协议结构的注释，
// 接口用途、权限、错误码的状态码和含义取自 docs/api/open.md，各接口有哪些错误码写在 apiOps 里，长度和数量上限取自本包的常量。改了以后重新生成：
//
//	cd server && go test ./internal/open -run TestOpenAPI -update-openapi

var updateOpenAPI = flag.Bool("update-openapi", false, "重新生成 open/openapi.yaml")

const (
	openAPIFile = "../../../open/openapi.yaml"
	openAPIDoc  = "../../../docs/api/open.md"
)

// apiOp 是一个接口：路径参数写成 {名称}，query、req 为空时没有。
type apiOp struct {
	method, path, id string
	query, req, resp any
	status           []int
	errors           string // 除了各接口都有的，还会返回的错误码
}

var apiOps = []apiOp{
	{"POST", "/auth/token", "getToken", nil, protocol.OpenTokenRequest{}, protocol.OpenTokenResponse{}, []int{200}, "invalid_request invalid_credentials payload_too_large"},
	{"POST", "/messages", "sendMessage", nil, protocol.OpenSendRequest{}, protocol.OpenSendResponse{}, []int{201, 200},
		"invalid_request receiver_not_allowed not_found payload_too_large receiver_rate_limited"},
	{"POST", "/messages/{message_id}/recall", "recallMessage", nil, nil, protocol.OpenRecallResponse{}, []int{200}, "recall_expired not_found"},
	{"PUT", "/cards/{message_id}", "updateCard", nil, protocol.OpenCardUpdateRequest{}, protocol.OpenCardUpdateResponse{}, []int{200},
		"invalid_request not_found message_recalled payload_too_large"},
	{"GET", "/contacts/departments", "listDepartments", nil, nil, protocol.OpenDeptsResponse{}, []int{200}, ""},
	{"GET", "/contacts/users", "listUsers", protocol.OpenContactUsersQuery{}, nil, protocol.OpenContactUsersResponse{}, []int{200}, "invalid_request not_found"},
	{"GET", "/contacts/users/{user_id}", "getUser", nil, nil, protocol.OpenContactUser{}, []int{200}, "not_found"},
	{"POST", "/contacts/users/resolve", "resolveUsers", nil, protocol.OpenResolveRequest{}, protocol.OpenResolveResponse{}, []int{200}, "invalid_request payload_too_large"},
	{"POST", "/files", "uploadFile", nil, FileUploadRequest{}, protocol.OpenFileUploadResponse{}, []int{201}, "invalid_request file_type_not_allowed file_too_large"},
}

// 各接口都会返回的错误码；换令牌的接口没有 unauthorized。
const commonErrors = "unauthorized app_disabled ip_not_allowed scope_required rate_limited internal unavailable"

// mdRows 是文档里 head 开头的表格，每行按列拆开，去掉反引号和链接地址。
func mdRows(t *testing.T, doc, head string) (rows [][]string) {
	t.Helper()
	_, rest, ok := strings.Cut(doc, "\n"+head)
	if !ok {
		t.Fatalf("文档里没有表格 %s", head)
	}
	link := regexp.MustCompile(`\[([^]]*)\]\([^)]*\)`)
	for _, line := range strings.Split(rest, "\n")[2:] {
		if !strings.HasPrefix(line, "| ") {
			break
		}
		cells := strings.Split(strings.Trim(strings.ReplaceAll(link.ReplaceAllString(line, "$1"), "`", ""), "| "), " | ")
		rows = append(rows, cells)
	}
	return rows
}

// buildOpenAPI 生成整个描述。
func buildOpenAPI(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(openAPIDoc)
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	use, scope := map[string]string{}, map[string]string{}
	for _, r := range mdRows(t, doc, "| 方法与路径 |") {
		use[r[0]], scope[r[0]] = r[1], r[2]
	}
	statusOf, meaning := map[string]int{}, map[string]string{}
	var codes []string
	for _, r := range mdRows(t, doc, "| code | HTTP | 含义与调用方处理 |") {
		n, err := strconv.Atoi(r[1])
		if err != nil || len(r) != 3 {
			t.Fatalf("错误码表 %v：%v", r, err)
		}
		codes, statusOf[r[0]], meaning[r[0]] = append(codes, r[0]), n, r[2]
	}

	s := newSpec(t)
	paths := object{}
	param := func(in, name string, required bool, schema object, desc string) object {
		return object{{"name", name}, {"in", in}, {"required", required}, {"schema", schema}, {"description", desc}}
	}
	body := func(kind string, v any) object {
		return object{{"content", object{{kind, object{{"schema", s.ref(reflect.TypeOf(v))}}}}}}
	}
	for _, op := range apiOps {
		key := op.method + " /open/v1" + op.path
		if use[key] == "" {
			t.Fatalf("%s 没有写进 docs/api/open.md 的接口一览", key)
		}
		mine := strings.Fields(commonErrors + " " + op.errors)
		o := object{{"operationId", op.id}, {"summary", use[key]}}
		if op.path == "/auth/token" {
			mine = mine[1:]
			o = append(o, kvPair{"security", list{}})
		}
		slices.SortFunc(mine, func(a, b string) int { return slices.Index(codes, a) - slices.Index(codes, b) })
		o = append(o, kvPair{"description", "需要的权限范围：" + scope[key] + "。错误码：" + strings.Join(mine, "、") + "。"})
		var params list
		if strings.Contains(op.path, "{message_id}") {
			params = append(params, param("path", "message_id", true, object{{"type", "string"}, {"format", "uuid"}}, "发消息时返回的消息 ID"))
		}
		if strings.Contains(op.path, "{user_id}") {
			params = append(params, param("path", "user_id", true, object{{"type", "integer"}, {"format", "int64"}}, "用户 ID"))
		}
		if op.query != nil {
			typ := reflect.TypeOf(op.query)
			for i := range typ.NumField() {
				f := typ.Field(i)
				params = append(params, param("query", f.Tag.Get("form"), false, s.typeOf(f.Type), s.comments[typ.Name()+"."+f.Name]))
			}
		}
		if params != nil {
			o = append(o, kvPair{"parameters", params})
		}
		if op.req != nil {
			kind := "application/json"
			if op.path == "/files" {
				kind = "multipart/form-data"
			}
			o = append(o, kvPair{"requestBody", append(object{{"required", true}}, body(kind, op.req)...)})
		}
		responses := object{}
		for i, status := range op.status {
			desc := "成功"
			if i > 0 {
				desc = "同一个 request_id 的重复请求，返回第一次的结果"
			}
			responses = append(responses, kvPair{strconv.Itoa(status), append(object{{"description", desc}}, body("application/json", op.resp)...)})
		}
		var statuses []int
		for _, c := range mine {
			if statusOf[c] == 0 {
				t.Fatalf("错误码 %s 没有写进 docs/api/open.md", c)
			}
			statuses = append(statuses, statusOf[c])
		}
		slices.Sort(statuses)
		for _, n := range slices.Compact(statuses) {
			responses = append(responses, kvPair{strconv.Itoa(n), object{{"$ref", "#/components/responses/" + responseName(n)}}})
		}
		o = append(o, kvPair{"responses", responses})
		item := object{{strings.ToLower(op.method), o}}
		paths = append(paths, kvPair{op.path, item})
	}

	failures := object{}
	errorBody := body("application/json", protocol.OpenError{})
	for _, n := range slices.Compact(slices.Sorted(maps.Values(statusOf))) {
		var lines []string
		for _, c := range codes {
			if statusOf[c] == n {
				lines = append(lines, c+"："+meaning[c])
			}
		}
		r := object{{"description", strings.Join(lines, "\n")}}
		if n == http.StatusTooManyRequests {
			r = append(r, kvPair{"headers", object{{"Retry-After", object{{"schema", object{{"type", "integer"}}}, {"description", "多少秒后可以重试"}}}}})
		}
		failures = append(failures, kvPair{responseName(n), append(r, errorBody...)})
	}
	for key := range extra {
		if !s.used[key] { // 字段改名、删掉以后，这里的限制不会悄悄失效
			t.Errorf("extra 里的 %s 没有用到", key)
		}
	}
	schemas := object{}
	for _, name := range slices.Sorted(maps.Keys(s.schemas)) {
		schemas = append(schemas, kvPair{name, s.schemas[name]})
	}

	var b strings.Builder
	b.WriteString("# 开放接口的 OpenAPI 3 描述。由 server/internal/open/openapi_test.go 生成，不要手改；规则和示例见接入指南和 docs/api/open.md。\n")
	writeYAML(&b, object{
		{"openapi", "3.0.3"},
		{"info", object{{"title", "局域网 IM 工作台开放接口"}, {"version", "v1"},
			{"description", "登记为应用的内部系统和脚本用它发消息、更新卡片、读通讯录、上传文件。v1 只增不改：调用方要忽略不认识的响应字段，出错时只按 code 判断。"}}},
		{"servers", list{object{{"url", "https://{host}/open/v1"}, {"description", "只走 HTTPS，服务器证书由内网根证书签发"},
			{"variables", object{{"host", object{{"default", "im.example.local"}, {"description", "本系统服务器的域名"}}}}}}}},
		{"security", list{object{{"appToken", list{}}}}},
		{"paths", paths},
		{"components", object{
			{"securitySchemes", object{{"appToken", object{{"type", "http"}, {"scheme", "bearer"}, {"description", "换令牌接口返回的 access_token，以 oat_ 开头，2 小时有效"}}}}},
			{"responses", failures},
			{"schemas", schemas},
		}},
	}, 0)
	return b.String()
}

// responseName 是错误响应在 components 里的名字，如 TooManyRequests。
func responseName(status int) string {
	return strings.ReplaceAll(http.StatusText(status), " ", "")
}

func TestOpenAPI(t *testing.T) {
	want := buildOpenAPI(t)
	if *updateOpenAPI {
		if err := os.WriteFile(openAPIFile, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(openAPIFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Error("open/openapi.yaml 不是最新的，请在 server 目录运行：go test ./internal/open -run TestOpenAPI -update-openapi")
	}

	// 描述里的接口和实际挂上的一样多。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	pass := func(*gin.Context) {}
	NewHandler(New(Config{}), pass, []gin.HandlerFunc{pass}, func(*gin.Context) int64 { return 0 }).Register(r)
	param := regexp.MustCompile(`\{\w+\}`)
	var have, listed []string
	for _, x := range r.Routes() {
		if path, ok := strings.CutPrefix(x.Path, "/open/v1"); ok {
			have = append(have, x.Method+" "+path)
		}
	}
	for _, op := range apiOps {
		listed = append(listed, op.method+" "+param.ReplaceAllString(op.path, ":id"))
	}
	slices.Sort(have)
	slices.Sort(listed)
	if !slices.Equal(have, listed) {
		t.Errorf("实际的接口 %v\n描述的接口 %v", have, listed)
	}
}
