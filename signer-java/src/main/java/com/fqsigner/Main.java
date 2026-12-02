package com.fqsigner;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicLong;

/**
 * 轻量 HTTP 服务：仅依赖 JDK 自带的 com.sun.net.httpserver。
 *
 * 提供与原 unidbg 服务兼容的接口子集，Go 端直接复用：
 *   GET  /api/health
 *   GET  /api/fqnovel/chapter/{bookId}/{chapterId}
 *   POST /api/fq-signature/generateSignature
 *   POST /api/fq-signature/generateSignatureWithMap
 *   GET  /api/fq-signature/health
 */
public class Main {

    private static FqConfig cfg;
    private static Signer signer;
    private static ChapterService chapters;
    private static KeyService keyService;
    private static final AtomicLong REQUESTS = new AtomicLong();
    private static final AtomicLong ERRORS = new AtomicLong();

    public static void main(String[] args) throws Exception {
        int port = envInt("PORT", 9999);
        cfg = FqConfig.defaults();

        Log.info("=== 番茄签名服务（轻量版） ===");
        Log.info("端口: {}  设备: {} / {}", port, cfg.getDeviceBrand(), cfg.getDeviceType());

        signer = new Signer(cfg);
        keyService = new KeyService(signer, cfg);
        chapters = new ChapterService(signer, cfg, keyService);

        // 启动时预热内容密钥
        try {
            keyService.getContentKey();
            Log.info("✓ 内容密钥就绪");
        } catch (Exception e) {
            Log.warn("内容密钥预热失败（首次取章时会重试）: {}", e.getMessage());
        }

        HttpServer server = HttpServer.create(new InetSocketAddress(port), 128);
        server.setExecutor(Executors.newFixedThreadPool(envInt("THREADS", 4)));

        server.createContext("/api/health", Main::handleHealth);
        server.createContext("/api/fq-signature/health", Main::handleHealth);
        server.createContext("/api/fq-signature/generateSignature", Main::handleSignString);
        server.createContext("/api/fq-signature/generateSignatureWithMap", Main::handleSignMap);
        server.createContext("/api/fqnovel/chapter/", Main::handleChapter);
        server.createContext("/api/device", Main::handleSetDevice);

        Runtime.getRuntime().addShutdownHook(new Thread(() -> {
            Log.info("正在关闭…");
            server.stop(1);
            TempFileUtils.cleanup();
        }));

        server.start();
        Log.info("服务已启动: http://0.0.0.0:{}", port);
    }

    // ---------- 健康检查 ----------

    private static void handleHealth(HttpExchange ex) throws IOException {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("status", "UP");
        m.put("service", "fq-signer");
        m.put("requests", REQUESTS.get());
        m.put("errors", ERRORS.get());
        m.put("deviceId", signer.config().getDeviceId());
        m.put("timestamp", System.currentTimeMillis());
        sendJson(ex, 200, toJson(m));
    }

    // ---------- 签名接口 ----------

    private static void handleSignString(HttpExchange ex) throws IOException {
        REQUESTS.incrementAndGet();
        if (!"POST".equalsIgnoreCase(ex.getRequestMethod())) {
            sendJson(ex, 405, "{\"error\":\"method not allowed\"}");
            return;
        }
        try {
            String body = readBody(ex);
            String url = Json.getString(body, "url");
            String headers = Json.getString(body, "headers");
            if (url == null || url.isEmpty()) {
                sendJson(ex, 400, "{\"error\":\"url required\"}");
                return;
            }
            Map<String, String> sig = signer.sign(url, headers == null ? "" : headers);
            sendJson(ex, 200, mapToJson(sig));
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("签名失败", e);
            sendJson(ex, 500, "{\"error\":\"" + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    private static void handleSignMap(HttpExchange ex) throws IOException {
        REQUESTS.incrementAndGet();
        if (!"POST".equalsIgnoreCase(ex.getRequestMethod())) {
            sendJson(ex, 405, "{\"error\":\"method not allowed\"}");
            return;
        }
        try {
            String body = readBody(ex);
            String url = Json.getString(body, "url");
            Map<String, String> headerMap = Json.getStringMap(body, "headerMap");
            if (url == null || url.isEmpty()) {
                sendJson(ex, 400, "{\"error\":\"url required\"}");
                return;
            }
            Map<String, String> sig = signer.sign(url, headerMap);
            sendJson(ex, 200, mapToJson(sig));
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("签名失败", e);
            sendJson(ex, 500, "{\"error\":\"" + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    // ---------- 设备切换 ----------

    /**
     * 运行时切换模拟设备。
     *
     * POST /api/device
     * {"deviceId":"...","installId":"...","cdid":"...","deviceBrand":"...",
     *  "deviceType":"...","osVersion":"...","resolution":"...","dpi":"..."}
     *
     * 设备被限流后，由上层注册新设备并推过来；内容密钥与设备绑定，切换后立即失效。
     */
    private static void handleSetDevice(HttpExchange ex) throws IOException {
        if (!"POST".equalsIgnoreCase(ex.getRequestMethod())) {
            sendJson(ex, 405, "{\"ok\":false,\"error\":\"method not allowed\"}");
            return;
        }
        try {
            String body = readBody(ex);
            String deviceId = Json.getString(body, "deviceId");
            if (deviceId == null || deviceId.trim().isEmpty()) {
                sendJson(ex, 400, "{\"ok\":false,\"error\":\"deviceId required\"}");
                return;
            }
            cfg.updateDevice(
                    Json.getString(body, "deviceBrand"),
                    Json.getString(body, "deviceType"),
                    deviceId,
                    Json.getString(body, "installId"),
                    Json.getString(body, "cdid"),
                    Json.getString(body, "resolution"),
                    Json.getString(body, "dpi"),
                    Json.getString(body, "osVersion"));
            // 内容密钥与设备绑定：立刻重新申请，避免切换后的第一读拿不到密钥
            keyService.invalidate();
            try {
                keyService.getContentKey();
            } catch (Exception e) {
                Log.warn("新设备内容密钥申请失败: {}", e.getMessage());
                sendJson(ex, 200, "{\"ok\":false,\"deviceId\":\"" + ChapterService.jsonEscape(cfg.getDeviceId())
                        + "\",\"error\":\"" + ChapterService.jsonEscape("新设备密钥申请失败: " + e.getMessage()) + "\"}");
                return;
            }
            Log.info("设备已切换: deviceId={} installId={}", cfg.getDeviceId(), cfg.getInstallId());
            sendJson(ex, 200, "{\"ok\":true,\"deviceId\":\"" + ChapterService.jsonEscape(cfg.getDeviceId())
                    + "\",\"installId\":\"" + ChapterService.jsonEscape(cfg.getInstallId()) + "\"}");
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("设备切换失败", e);
            sendJson(ex, 500, "{\"ok\":false,\"error\":\"" + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    // ---------- 正文接口 ----------

    private static void handleChapter(HttpExchange ex) throws IOException {
        REQUESTS.incrementAndGet();
        String path = ex.getRequestURI().getPath();
        // /api/fqnovel/chapter/{bookId}/{chapterId}
        String[] parts = path.split("/");
        if (parts.length < 6) {
            sendJson(ex, 400, "{\"code\":-1,\"message\":\"usage: /api/fqnovel/chapter/{bookId}/{chapterId}\"}");
            return;
        }
        String bookId = parts[4];
        String chapterId = parts[5];

        long t0 = System.currentTimeMillis();
        try {
            String text = chapters.fetchChapter(bookId, chapterId);
            if (text == null) {
                ERRORS.incrementAndGet();
                sendJson(ex, 200, "{\"code\":-1,\"message\":\"获取章节失败（可能触发风控或设备需更新）\"}");
                return;
            }
            String plain = stripLeadingTitle(stripHtml(text), extractTitle(text));
            StringBuilder out = new StringBuilder(plain.length() * 2 + 256);
            out.append("{\"code\":0,\"message\":\"success\",\"data\":{");
            out.append("\"chapterId\":\"").append(chapterId).append("\",");
            out.append("\"bookId\":\"").append(bookId).append("\",");
            out.append("\"title\":\"").append(ChapterService.jsonEscape(extractTitle(text))).append("\",");
            out.append("\"txtContent\":\"").append(ChapterService.jsonEscape(plain)).append("\",");
            out.append("\"rawContent\":\"").append(ChapterService.jsonEscape(text)).append("\",");
            out.append("\"wordCount\":").append(countChars(plain));
            out.append("}}");
            sendJson(ex, 200, out.toString());
            Log.debug("章节 {} 完成，耗时 {} ms", chapterId, System.currentTimeMillis() - t0);
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("取章失败 " + chapterId, e);
            sendJson(ex, 200, "{\"code\":-1,\"message\":\""
                    + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    private static String extractTitle(String html) {
        int i = html.indexOf("<h1");
        if (i < 0) {
            return "";
        }
        int gt = html.indexOf('>', i);
        int end = html.indexOf("</h1>", gt);
        if (gt < 0 || end < 0) {
            return "";
        }
        return stripHtml(html.substring(gt + 1, end)).trim();
    }

    /** 去掉正文开头重复的章标题（正文 HTML 里的 h1 与接口返回的 title 重复）。 */
    static String stripLeadingTitle(String body, String title) {
        if (body == null || body.isEmpty() || title == null || title.isEmpty()) {
            return body;
        }
        String want = title.replaceAll("\\s+", "");
        int ti = 0;
        int i = 0;
        for (; i < body.length() && ti < want.length(); i++) {
            char c = body.charAt(i);
            if (Character.isWhitespace(c)) {
                continue;
            }
            if (c != want.charAt(ti)) {
                return body;
            }
            ti++;
        }
        if (ti < want.length()) {
            return body;
        }
        while (i < body.length() && Character.isWhitespace(body.charAt(i))) {
            i++;
        }
        return body.substring(i);
    }

    private static int countChars(String s) {
        return s.codePointCount(0, s.length());
    }

    /** 去标签 + 保留段落换行。 */
    static String stripHtml(String s) {
        String t = s;
        // 段落边界转换行
        t = t.replaceAll("(?i)</p\\s*>", "\n");
        t = t.replaceAll("(?i)<br\\s*/?>", "\n");
        t = t.replaceAll("(?i)</div\\s*>", "\n");
        // 标题单独成行，避免与正文首段粘在一起
        t = t.replaceAll("(?i)</h[1-6]\\s*>", "\n");
        // 去 CDATA / 注释
        t = t.replaceAll("(?s)<!\\[CDATA\\[.*?\\]\\]>", "");
        t = t.replaceAll("(?s)<!--.*?-->", "");
        // 去 script/style
        t = t.replaceAll("(?s)<script.*?</script>", "");
        t = t.replaceAll("(?s)<style.*?</style>", "");
        // 去其余标签
        t = t.replaceAll("<[^>]+>", "");
        // HTML 实体
        t = t.replace("&nbsp;", " ").replace("&amp;", "&")
             .replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"");
        // 规整空行
        StringBuilder sb = new StringBuilder(t.length());
        boolean prevNl = false;
        for (int i = 0; i < t.length(); i++) {
            char c = t.charAt(i);
            if (c == '\n' || c == '\r') {
                if (!prevNl) {
                    sb.append('\n');
                    prevNl = true;
                }
            } else if (c == ' ' || c == '\t' || c == '\u3000') {
                if (!prevNl) {
                    sb.append(c);
                }
            } else {
                sb.append(c);
                prevNl = false;
            }
        }
        return sb.toString().trim();
    }

    // ---------- 工具 ----------

    private static String readBody(HttpExchange ex) throws IOException {
        // Java 8 没有 InputStream.readAllBytes()，手动读流。
        // 请求体都很小（JSON），默认缓冲区即可。
        InputStream in = ex.getRequestBody();
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        byte[] buf = new byte[4096];
        int n;
        while ((n = in.read(buf)) != -1) {
            bos.write(buf, 0, n);
        }
        return new String(bos.toByteArray(), StandardCharsets.UTF_8);
    }

    private static void sendJson(HttpExchange ex, int status, String body) throws IOException {
        byte[] data = body.getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", "application/json; charset=utf-8");
        ex.sendResponseHeaders(status, data.length);
        try (OutputStream os = ex.getResponseBody()) {
            os.write(data);
        }
    }

    private static String mapToJson(Map<String, String> m) {
        StringBuilder sb = new StringBuilder("{");
        boolean first = true;
        for (Map.Entry<String, String> e : m.entrySet()) {
            if (!first) {
                sb.append(',');
            }
            first = false;
            sb.append('"').append(ChapterService.jsonEscape(e.getKey())).append("\":\"")
              .append(ChapterService.jsonEscape(e.getValue())).append('"');
        }
        return sb.append('}').toString();
    }

    private static String toJson(Map<String, Object> m) {
        StringBuilder sb = new StringBuilder("{");
        boolean first = true;
        for (Map.Entry<String, Object> e : m.entrySet()) {
            if (!first) {
                sb.append(',');
            }
            first = false;
            sb.append('"').append(e.getKey()).append("\":");
            Object v = e.getValue();
            if (v instanceof Number || v instanceof Boolean) {
                sb.append(v);
            } else {
                sb.append('"').append(ChapterService.jsonEscape(String.valueOf(v))).append('"');
            }
        }
        return sb.append('}').toString();
    }

    private static int envInt(String key, int def) {
        String v = System.getenv(key);
        if (v == null || v.isEmpty()) {
            return def;
        }
        try {
            return Integer.parseInt(v);
        } catch (NumberFormatException e) {
            return def;
        }
    }
}
