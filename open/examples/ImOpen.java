import java.io.InputStream;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpRequest.BodyPublishers;
import java.net.http.HttpResponse;
import java.net.http.HttpResponse.BodyHandlers;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;
import java.security.cert.CertificateFactory;
import java.time.Duration;
import java.util.UUID;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManagerFactory;

/**
 * 开放接口 Java 示例：给一个人发文字、文件和卡片，再更新卡片。只用 JDK 自带的类，Java 11 以上，运行 java ImOpen.java；
 * Windows 上 Java 17 以下的版本要写成 java -Dfile.encoding=UTF-8 ImOpen.java。
 *
 * <p>环境变量同 im_open.py：IM_URL、IM_CA（根证书文件）、IM_APP_ID、IM_APP_SECRET、IM_EMPLOYEE_NO。
 *
 * <p>这里只让本程序信任内网根证书。已有的系统也可以把根证书导入 JDK 的证书库：keytool -importcert -cacerts -alias im-root -file 根证书文件。
 * 不要写信任所有证书的 TrustManager。为了不依赖其他库，这里用字符串拼 JSON；正式程序请用项目里已有的 JSON 库。
 */
public class ImOpen {
    private static final int TRIES = 5;

    private final String base;
    private final HttpClient http;
    private String token;

    ImOpen(String url, Path ca) throws Exception {
        base = url.replaceAll("/+$", "") + "/open/v1";
        KeyStore trusted = KeyStore.getInstance(KeyStore.getDefaultType());
        trusted.load(null, null);
        try (InputStream in = Files.newInputStream(ca)) {
            trusted.setCertificateEntry("im-root", CertificateFactory.getInstance("X.509").generateCertificate(in));
        }
        TrustManagerFactory trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        trust.init(trusted);
        SSLContext tls = SSLContext.getInstance("TLS");
        tls.init(null, trust.getTrustManagers(), null);
        http = HttpClient.newBuilder().sslContext(tls).connectTimeout(Duration.ofSeconds(10)).build();
    }

    /** 换访问令牌。令牌 2 小时有效，长期运行的程序在剩余 10 分钟时换新，同一应用的多个进程共用一个。 */
    void login(String appId, String secret) throws Exception {
        token = field(json("POST", "/auth/token", "{\"app_id\":" + quote(appId) + ",\"app_secret\":" + quote(secret) + "}"), "access_token");
    }

    /** 发一条消息，返回消息 ID。重试时用同一个 request_id，不会重复发出。 */
    String send(String userId, String kind, String content) throws Exception {
        return field(json("POST", "/messages", "{\"request_id\":\"" + UUID.randomUUID() + "\",\"to\":{\"type\":\"user\",\"id\":" + userId
            + "},\"kind\":\"" + kind + "\",\"content\":" + content + "}"), "message_id");
    }

    /** 上传文件，返回 file_id。 */
    String upload(String name, byte[] content) throws Exception {
        String boundary = UUID.randomUUID().toString();
        String head = "--" + boundary + "\r\nContent-Disposition: form-data; name=\"name\"\r\n\r\n" + name + "\r\n--" + boundary
            + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"file\"\r\n\r\n";
        byte[] a = head.getBytes(StandardCharsets.UTF_8);
        byte[] b = ("\r\n--" + boundary + "--\r\n").getBytes(StandardCharsets.UTF_8);
        byte[] body = new byte[a.length + content.length + b.length];
        System.arraycopy(a, 0, body, 0, a.length);
        System.arraycopy(content, 0, body, a.length, content.length);
        System.arraycopy(b, 0, body, a.length + content.length, b.length);
        return field(call("POST", "/files", "multipart/form-data; boundary=" + boundary, body), "file_id");
    }

    String json(String method, String path, String body) throws Exception {
        return call(method, path, "application/json", body.getBytes(StandardCharsets.UTF_8));
    }

    /** 调一个接口，返回响应体；429 和 503 按 Retry-After 等一会儿再试。 */
    private String call(String method, String path, String type, byte[] body) throws Exception {
        Duration limit = path.equals("/files") ? Duration.ofMinutes(5) : Duration.ofSeconds(60); // 传文件和服务器的时限一样
        for (int i = 1; ; i++) {
            HttpRequest.Builder req = HttpRequest.newBuilder(URI.create(base + path)).timeout(limit)
                .header("Content-Type", type).method(method, BodyPublishers.ofByteArray(body));
            if (token != null) {
                req.header("Authorization", "Bearer " + token);
            }
            HttpResponse<String> resp = http.send(req.build(), BodyHandlers.ofString(StandardCharsets.UTF_8));
            int status = resp.statusCode();
            if (status / 100 == 2) {
                return resp.body();
            }
            if (i == TRIES || status != 429 && status != 503) {
                throw new IllegalStateException(method + " " + path + " 失败：" + status + " " + resp.body());
            }
            Thread.sleep(1000L * Integer.parseInt(resp.headers().firstValue("Retry-After").orElse("3")));
        }
    }

    /** 取一个文字或数字字段，只适合这里的简单响应。 */
    static String field(String json, String name) {
        Matcher m = Pattern.compile("\"" + name + "\":\"?([^\",}]*)").matcher(json);
        if (!m.find()) {
            throw new IllegalStateException("响应里没有 " + name + "：" + json);
        }
        return m.group(1);
    }

    static String quote(String s) {
        return "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\"";
    }

    static String env(String name) {
        String v = System.getenv(name);
        if (v == null || v.isEmpty()) {
            throw new IllegalStateException("没有设置环境变量 " + name);
        }
        return v;
    }

    public static void main(String[] args) throws Exception {
        ImOpen im = new ImOpen(env("IM_URL"), Path.of(env("IM_CA")));
        im.login(env("IM_APP_ID"), env("IM_APP_SECRET"));
        String user = field(im.json("POST", "/contacts/users/resolve", "{\"id_type\":\"employee_no\",\"values\":[" + quote(env("IM_EMPLOYEE_NO")) + "]}"), "user_id");
        if (user.equals("null")) {
            throw new IllegalStateException("找不到这个工号，或不在应用的可见范围内");
        }
        im.send(user, "text", "{\"text\":\"夜间全量备份完成：db-01，耗时 42 分钟\"}");
        String report = im.upload("夜间备份报告.txt", "db-01 正常\n".getBytes(StandardCharsets.UTF_8));
        im.send(user, "file", "{\"file\":{\"id\":" + report + "}}");
        String card = im.send(user, "card", "{\"title\":\"数据库主机磁盘使用率\",\"status\":{\"text\":\"严重\",\"tone\":\"bad\"},"
            + "\"fields\":[{\"label\":\"主机\",\"value\":\"db-01\"}],\"buttons\":[{\"text\":\"查看详情\",\"url\":\"https://monitor.example.local/alert/123\"}]}");
        im.json("PUT", "/cards/" + card, "{\"card\":{\"title\":\"数据库主机磁盘使用率\",\"status\":{\"text\":\"已恢复\",\"tone\":\"ok\"}}}");
        System.out.println("全部发出，卡片 " + card);
    }
}
