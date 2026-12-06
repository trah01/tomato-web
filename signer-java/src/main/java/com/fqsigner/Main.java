package com.fqsigner;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicLong;

/**
 * 轻量 HTTP 签名与批量正文服务：
 *   GET  /api/health
 *   GET  /api/fq-signature/health
 *   POST /api/fq-signature/generateSignature
 *   POST /api/fq-signature/generateSignatureWithMap
 *   POST /api/fqnovel/chapter/batch
 *   GET  /api/fqnovel/chapter/{bookId}/{chapterId}
 *   POST /api/device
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

        // 仅在显式配置了自有 FQ_DEVICE_ID 时启动预热，避免默认示例设备白打一次风控请求
        String envDev = System.getenv("FQ_DEVICE_ID");
        if (envDev != null && !envDev.trim().isEmpty()) {
            try {
                keyService.getContentKey();
                Log.info("✓ 内容密钥就绪");
            } catch (Exception e) {
                Log.warn("内容密钥预热失败（首次取章时会重试）: {}", e.getMessage());
            }
        }

        HttpServer server = HttpServer.create(new InetSocketAddress(port), 128);
        server.setExecutor(Executors.newFixedThreadPool(envInt("THREADS", 4)));

        server.createContext("/api/health", Main::handleHealth);
        server.createContext("/api/fq-signature/health", Main::handleHealth);
        server.createContext("/api/fq-signature/generateSignature", Main::handleSignString);
        server.createContext("/api/fq-signature/generateSignatureWithMap", Main::handleSignMap);
        server.createContext("/api/fqnovel/chapter/batch", Main::handleChapterBatch);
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

            String pushedKey = Json.getString(body, "contentKey");
            if (pushedKey != null && pushedKey.trim().length() == 32) {
                keyService.setContentKey(pushedKey);
            } else {
                keyService.invalidate();
                try {
                    keyService.getContentKey();
                } catch (Exception e) {
                    Log.warn("新设备内容密钥申请失败: {}", e.getMessage());
                    sendJson(ex, 200, "{\"ok\":false,\"deviceId\":\"" + ChapterService.jsonEscape(cfg.getDeviceId())
                            + "\",\"error\":\"" + ChapterService.jsonEscape("新设备密钥申请失败: " + e.getMessage()) + "\"}");
                    return;
                }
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

    private static void handleChapterBatch(HttpExchange ex) throws IOException {
        REQUESTS.incrementAndGet();
        if (!"POST".equalsIgnoreCase(ex.getRequestMethod())) {
            sendJson(ex, 405, "{\"code\":-1,\"message\":\"method not allowed\"}");
            return;
        }
        try {
            String body = readBody(ex);
            String bookId = Json.getString(body, "bookId");
            List<String> ids = Json.getStringList(body, "chapterIds");
            if (ids.isEmpty()) {
                String csv = Json.getString(body, "itemIds");
                if (csv != null && !csv.trim().isEmpty()) {
                    ids = new ArrayList<>(Arrays.asList(csv.split(",")));
                }
            }
            if (ids.isEmpty()) {
                sendJson(ex, 400, "{\"code\":-1,\"message\":\"chapterIds required\"}");
                return;
            }
            Map<String, ChapterService.ChapterData> got = chapters.fetchBatch(bookId, ids);
            if (got.isEmpty()) {
                ERRORS.incrementAndGet();
                sendJson(ex, 200, "{\"code\":-1,\"message\":\"批量获取章节失败（可能触发风控或设备需更新）\"}");
                return;
            }
            StringBuilder out = new StringBuilder(got.size() * 4096 + 128);
            out.append("{\"code\":0,\"message\":\"success\",\"data\":{\"chapters\":{");
            boolean first = true;
            for (Map.Entry<String, ChapterService.ChapterData> entry : got.entrySet()) {
                if (!first) {
                    out.append(',');
                }
                first = false;
                ChapterService.ChapterData d = entry.getValue();
                out.append('"').append(ChapterService.jsonEscape(entry.getKey())).append("\":{");
                out.append("\"chapterId\":\"").append(ChapterService.jsonEscape(d.chapterId)).append("\",");
                out.append("\"bookId\":\"").append(ChapterService.jsonEscape(bookId == null ? "" : bookId)).append("\",");
                out.append("\"title\":\"").append(ChapterService.jsonEscape(d.title)).append("\",");
                out.append("\"txtContent\":\"").append(ChapterService.jsonEscape(d.txtContent)).append("\",");
                out.append("\"rawContent\":\"").append(ChapterService.jsonEscape(d.rawContent)).append("\",");
                out.append("\"wordCount\":").append(d.wordCount);
                out.append('}');
            }
            out.append("}}}");
            sendJson(ex, 200, out.toString());
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("批量取章失败", e);
            sendJson(ex, 200, "{\"code\":-1,\"message\":\"" + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    private static void handleChapter(HttpExchange ex) throws IOException {
        String path = ex.getRequestURI().getPath();
        if ("/api/fqnovel/chapter/batch".equals(path)) {
            handleChapterBatch(ex);
            return;
        }
        REQUESTS.incrementAndGet();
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
            String title = ChapterService.extractTitle(text);
            String plain = ChapterService.stripLeadingTitle(ChapterService.stripHtml(text), title);
            StringBuilder out = new StringBuilder(plain.length() * 2 + 256);
            out.append("{\"code\":0,\"message\":\"success\",\"data\":{");
            out.append("\"chapterId\":\"").append(chapterId).append("\",");
            out.append("\"bookId\":\"").append(bookId).append("\",");
            out.append("\"title\":\"").append(ChapterService.jsonEscape(title)).append("\",");
            out.append("\"txtContent\":\"").append(ChapterService.jsonEscape(plain)).append("\",");
            out.append("\"rawContent\":\"").append(ChapterService.jsonEscape(text)).append("\",");
            out.append("\"wordCount\":").append(ChapterService.countChars(plain));
            out.append("}}");
            sendJson(ex, 200, out.toString());
            Log.debug("章节 {} 完成，耗时 {} ms", chapterId, System.currentTimeMillis() - t0);
        } catch (Exception e) {
            ERRORS.incrementAndGet();
            Log.error("取章失败 " + chapterId, e);
            sendJson(ex, 200, "{\"code\":-1,\"message\":\"" + ChapterService.jsonEscape(e.getMessage()) + "\"}");
        }
    }

    private static String readBody(HttpExchange ex) throws IOException {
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
