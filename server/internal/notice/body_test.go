package notice

import (
	"strings"
	"testing"
)

const link = ` rel="noreferrer noopener" target="_blank"`

func TestCleanBody(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"白名单里的标签", `<h2>一</h2><h3>二</h3><h4>三</h4><p><strong>a</strong><b>b</b><em>c</em><i>d</i><u>e</u><s>f</s><br></p><hr><blockquote>g</blockquote>`,
			`<h2>一</h2><h3>二</h3><h4>三</h4><p><strong>a</strong><b>b</b><em>c</em><i>d</i><u>e</u><s>f</s><br></p><hr><blockquote>g</blockquote>`},
		{"列表和表格", `<ul><li>a</li></ul><ol start="3"><li>b</li></ol><table><thead><tr><th colspan="2">c</th></tr></thead><tbody><tr><td rowspan="3">d</td></tr></tbody></table>`,
			`<ul><li>a</li></ul><ol start="3"><li>b</li></ol><table><thead><tr><th colspan="2">c</th></tr></thead><tbody><tr><td rowspan="3">d</td></tr></tbody></table>`},
		{"大写", `<P ONCLICK="x()">a</P><SCRIPT>x()</SCRIPT>`, `<p>a</p>`},

		{"script 连内容去掉", `a<script>alert(1)</script>b<script src="//x/a.js"></script>`, `ab`},
		{"script 没有结束标签", `<p>a</p><script>alert(1)`, `<p>a</p>`},
		{"拼出来的 script", `<scr<script>ipt>alert(1)</script>`, `ipt&gt;alert(1)`},
		{"style 连内容去掉", `<style>p{color:red}</style><p>a</p>`, `<p>a</p>`},
		{"其他连内容去掉的", `<iframe src="http://x/">a</iframe><object data="x">b</object><noscript>c</noscript><template>d</template>` +
			`<svg onload="x()"><text>e</text></svg><math><mi>f</mi></math><head><title>g</title></head>h`, `h`},
		{"img 去掉", `<p>a<img src="http://x/a.png" onerror="alert(1)"></p>`, `<p>a</p>`},
		{"其他标签留文字", `<div><font color="red">a</font><span>b</span><h1>c</h1></div><form><input value="d"><button>e</button></form>`, `abce`},
		{"文本框里的标签当作文字", `<textarea><img src=x onerror=alert(1)></textarea>`, `&lt;img src=x onerror=alert(1)&gt;`},
		{"注释去掉", `a<!-- <script>x()</script> --><!--[if IE]><script>x()</script><![endif]-->b`, `ab`},

		{"事件属性", `<p onclick="x()" onmouseover=x()>a</p><table onload="x()"><tr><td onfocus="x()">b</td></tr></table>`,
			`<p>a</p><table><tr><td>b</td></tr></table>`},
		{"样式和标识", `<p style="background:url(javascript:x)" class="c" id="i" data-x="1" title="t" align="center">a</p>`, `<p>a</p>`},
		{"范围外的数", `<ol start="-1"><li></li></ol><ol start="100001"></ol><td colspan="1" rowspan="0">a</td><td colspan="101" rowspan="1001">b</td><td colspan="2x">c</td>`,
			`<ol><li></li></ol><ol></ol><td>a</td><td>b</td><td>c</td>`},
		{"边界上的数", `<ol start="0"></ol><ol start="100000"></ol><td colspan="100" rowspan="1000">a</td>`,
			`<ol start="0"></ol><ol start="100000"></ol><td colspan="100" rowspan="1000">a</td>`},

		{"http 和 https 链接", `<a href="http://a.test/x?b=1&amp;c=2">a</a><a href="HTTPS://b.test/" rel="opener" target="_self" onclick="x()">b</a>`,
			`<a href="http://a.test/x?b=1&amp;c=2"` + link + `>a</a><a href="https://b.test/"` + link + `>b</a>`},
		{"javascript 链接", `<a href="javascript:alert(1)">a</a><a href=" JaVaScRiPt:alert(1)">b</a><a href="java&#10;script:alert(1)">c</a><a href="&#106;avascript:alert(1)">d</a>`, `abcd`},
		{"data 和其他协议", `<a href="data:text/html,<script>x()</script>">a</a><a href="vbscript:x">b</a><a href="file:///c:/x">c</a><a href="mailto:a@b.test">d</a><a href="blob:http://x/1">e</a>`, `abcde`},
		{"不完整的地址", `<a href="/x">a</a><a href="//b.test/">b</a><a href="#c">c</a><a href="http:d">d</a><a href="http://">e</a><a href="">f</a><a>g</a>`, `abcdefg`},
		{"属性里的尖括号", `<a href="http://a.test/?q=<b>">a</a>`, `<a href="http://a.test/?q=&lt;b&gt;"` + link + `>a</a>`},
		{"文字转义", `1 &lt; 2 &amp;&amp; "3"`, `1 &lt; 2 &amp;&amp; &#34;3&#34;`},
	} {
		got, _ := cleanBody(c.in)
		if got != c.want {
			t.Errorf("%s：\n得到 %s\n应为 %s", c.name, got, c.want)
		}
		if again, _ := cleanBody(got); again != got {
			t.Errorf("%s：再净化一次变了：%s", c.name, again)
		}
	}
}

func TestPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"<p>各位同事：</p><p>元旦\n 假期&nbsp;&nbsp;3 天 &lt;重要&gt;</p>":      "各位同事：元旦 假期 3 天 <重要>",
		"<p><br></p><p>&nbsp;</p><table><tr><td></td></tr></table>": "",
		`<img src="http://x/a.png"><script>a</script>`:              "",
		`<a href="http://a.test/?q=<b>">链接</a>`:                     "链接",
	} {
		if _, got := cleanBody(in); got != want {
			t.Errorf("%s：得到 %q，应为 %q", in, got, want)
		}
	}
	if got := Text(`<p>one</p><p>t<strong>w</strong>o <a href="https://a.test/">3</a><br>4</p>`); got != "one two 3 4" {
		t.Errorf("分隔标签：%q", got)
	}
	if got := summaryOf(strings.Repeat("字", 101)); got != strings.Repeat("字", 100) {
		t.Errorf("摘要长度不对：%q", got)
	}
}
