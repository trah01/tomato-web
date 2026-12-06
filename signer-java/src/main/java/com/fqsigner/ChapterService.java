package com.fqsigner;

import javax.crypto.Cipher;
import javax.crypto.spec.IvParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.zip.GZIPInputStream;

/**
 * 章节内容服务：支持单章与批量（一次 batch_full 拉取多章）签名、请求、AES 解密与 HTML 清洗。
 */
public class ChapterService {

    private static final int MAX_BATCH_SIZE = 30;

    public static final class ChapterData {
        public final String chapterId;
        public final String title;
        public final String txtContent;
        public final String rawContent;
        public final int wordCount;

        public ChapterData(String chapterId, String title, String txtContent, String rawContent, int wordCount) {
            this.chapterId = chapterId;
            this.title = title;
            this.txtContent = txtContent;
            this.rawContent = rawContent;
            this.wordCount = wordCount;
        }
    }

    private final Signer signer;
    private final FqConfig cfg;
    private final KeyService keyService;

    public ChapterService(Signer signer, FqConfig cfg, KeyService keyService) {
        this.signer = signer;
        this.cfg = cfg;
        this.keyService = keyService;
    }

    /** 取单章正文。返回 null 表示失败或命中风控。 */
    public String fetchChapter(String bookId, String itemId) throws Exception {
        String body = requestBatchFull(bookId, itemId);
        if (body == null) {
            return null;
        }
        return extractAndDecrypt(body, itemId, keyService.getContentKey());
    }

    /** 单次请求批量拉取多章正文（对齐 fqnovel-unidbg /chapter/batch，大幅降低请求频次）。 */
    public Map<String, ChapterData> fetchBatch(String bookId, List<String> itemIds) throws Exception {
        Map<String, ChapterData> out = new LinkedHashMap<>();
        if (itemIds == null || itemIds.isEmpty()) {
            return out;
        }
        String keyHex = keyService.getContentKey();
        for (int start = 0; start < itemIds.size(); start += MAX_BATCH_SIZE) {
            int end = Math.min(start + MAX_BATCH_SIZE, itemIds.size());
            List<String> chunk = itemIds.subList(start, end);
            String joined = String.join(",", chunk);
            String body = requestBatchFull(bookId, joined);
            if (body == null) {
                break;
            }
            for (String id : chunk) {
                String html = extractAndDecrypt(body, id, keyHex);
                if (html == null || html.trim().isEmpty()) {
                    continue;
                }
                String title = extractTitle(html);
                String plain = stripLeadingTitle(stripHtml(html), title);
                if (!plain.isEmpty()) {
                    out.put(id, new ChapterData(id, title, plain, html, countChars(plain)));
                }
            }
        }
        return out;
    }

    private String requestBatchFull(String bookId, String itemIdsCsv) throws Exception {
        long ticket = System.currentTimeMillis();
        Map<String, String> params = cfg.batchFullParams(itemIdsCsv, bookId, false, ticket);
        String query = buildQuery(params);
        String url = FqConfig.BASE_URL + "/reading/reader/batch_full/v?" + query;

        Map<String, String> headers = new LinkedHashMap<>();
        headers.put("Cookie", cfg.cookie());
        headers.put("User-Agent", cfg.userAgent());
        headers.put("Accept", "application/json; charset=utf-8,application/x-protobuf");
        headers.put("Accept-Encoding", "gzip");
        headers.put("x-xs-from-web", "0");
        headers.put("x-ss-req-ticket", String.valueOf(ticket));
        headers.put("x-reading-request", ticket + "-" + (int) (Math.random() * 2000000000));
        headers.put("x-vc-bdturing-sdk-version", "3.7.2.cn");
        headers.put("lc", "101");
        headers.put("sdk-version", "2");
        headers.put("passport-sdk-version", "50564");
        headers.put("x-tt-store-region", "cn-zj");
        headers.put("x-tt-store-region-src", "did");

        Map<String, String> sig = signer.sign(url, headers);
        headers.putAll(sig);

        byte[] raw = httpGet(url, headers);
        if (raw.length == 0) {
            Log.warn("响应为空（签名可能未通过风控）");
            return null;
        }
        String body = unzip(raw);
        if (body.contains("\"code\":110") || body.contains("ILLEGAL_ACCESS")) {
            Log.warn("触发 ILLEGAL_ACCESS，设备可能被限流");
            return null;
        }
        return body;
    }

    private String extractAndDecrypt(String json, String itemId, String keyHex) throws Exception {
        String key = "\"" + itemId + "\"";
        int p = json.indexOf(key);
        if (p < 0) {
            return null;
        }
        int nextBrace = json.indexOf('}', p);
        int c = json.indexOf("\"content\"", p);
        if (c < 0 || (nextBrace > 0 && c > nextBrace && json.indexOf('{', p) > nextBrace)) {
            return null;
        }
        int q1 = json.indexOf('"', json.indexOf(':', c) + 1);
        if (q1 < 0) {
            return null;
        }
        StringBuilder sb = new StringBuilder();
        for (int i = q1 + 1; i < json.length(); i++) {
            char ch = json.charAt(i);
            if (ch == '\\' && i + 1 < json.length()) {
                char nx = json.charAt(i + 1);
                if (nx == '"' || nx == '\\') { sb.append(nx); i++; continue; }
                if (nx == 'n') { sb.append('\n'); i++; continue; }
                if (nx == 't') { sb.append('\t'); i++; continue; }
                if (nx == 'r') { sb.append('\r'); i++; continue; }
                if (nx == 'u' && i + 6 <= json.length()) {
                    sb.append((char) Integer.parseInt(json.substring(i + 2, i + 6), 16));
                    i += 5;
                    continue;
                }
                sb.append(nx);
                i++;
                continue;
            }
            if (ch == '"') {
                break;
            }
            sb.append(ch);
        }
        if (sb.length() == 0) {
            return null;
        }
        return decrypt(sb.toString(), keyHex);
    }

    /** AES-128-CBC 解密：前 16 字节为 IV。 */
    private String decrypt(String encryptedB64, String keyHex) throws Exception {
        byte[] key = hexToBytes(keyHex);
        byte[] raw = Base64.getDecoder().decode(encryptedB64);
        if (raw.length < 32) {
            return "";
        }
        byte[] iv = new byte[16];
        System.arraycopy(raw, 0, iv, 0, 16);
        byte[] ct = new byte[raw.length - 16];
        System.arraycopy(raw, 16, ct, 0, ct.length);

        Cipher cipher = Cipher.getInstance("AES/CBC/PKCS5Padding");
        cipher.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"), new IvParameterSpec(iv));
        byte[] plain = cipher.doFinal(ct);
        if (plain.length > 2 && (plain[0] & 0xFF) == 0x1F && (plain[1] & 0xFF) == 0x8B) {
            try (GZIPInputStream gz = new GZIPInputStream(new ByteArrayInputStream(plain))) {
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[8192];
                int n;
                while ((n = gz.read(buf)) > 0) {
                    bos.write(buf, 0, n);
                }
                return new String(bos.toByteArray(), StandardCharsets.UTF_8);
            }
        }
        return new String(plain, StandardCharsets.UTF_8);
    }

    static String extractTitle(String html) {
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

    static String stripLeadingTitle(String body, String title) {
        if (body == null || body.isEmpty() || title == null || title.isEmpty()) {
            return body;
        }
        String want = title.replaceAll("\\s+", "");
        int ti = 0, i = 0;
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

    static int countChars(String s) {
        return s.codePointCount(0, s.length());
    }

    static String stripHtml(String s) {
        String t = s.replaceAll("(?i)</p\\s*>", "\n")
                .replaceAll("(?i)<br\\s*/?>", "\n")
                .replaceAll("(?i)</div\\s*>", "\n")
                .replaceAll("(?i)</h[1-6]\\s*>", "\n")
                .replaceAll("(?s)<!\\[CDATA\\[.*?\\]\\]>", "")
                .replaceAll("(?s)<!--.*?-->", "")
                .replaceAll("(?s)<script.*?</script>", "")
                .replaceAll("(?s)<style.*?</style>", "")
                .replaceAll("<[^>]+>", "")
                .replace("&nbsp;", " ").replace("&amp;", "&")
                .replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"");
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

    private static byte[] httpGet(String urlStr, Map<String, String> headers) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setRequestMethod("GET");
        conn.setConnectTimeout(20000);
        conn.setReadTimeout(30000);
        for (Map.Entry<String, String> e : headers.entrySet()) {
            if (e.getValue() != null && !e.getValue().isEmpty()) {
                conn.setRequestProperty(e.getKey(), e.getValue());
            }
        }
        int code = conn.getResponseCode();
        InputStream is = code >= 400 ? conn.getErrorStream() : conn.getInputStream();
        if (is == null) {
            return new byte[0];
        }
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = is.read(buf)) > 0) {
            bos.write(buf, 0, n);
        }
        is.close();
        conn.disconnect();
        return bos.toByteArray();
    }

    private static String unzip(byte[] raw) {
        if (raw.length > 2 && (raw[0] & 0xFF) == 0x1F && (raw[1] & 0xFF) == 0x8B) {
            try (GZIPInputStream gz = new GZIPInputStream(new ByteArrayInputStream(raw))) {
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[8192];
                int n;
                while ((n = gz.read(buf)) > 0) {
                    bos.write(buf, 0, n);
                }
                return new String(bos.toByteArray(), StandardCharsets.UTF_8);
            } catch (Exception ignored) {
            }
        }
        return new String(raw, StandardCharsets.UTF_8);
    }

    private static byte[] hexToBytes(String hex) {
        int len = hex.length() / 2;
        byte[] out = new byte[len];
        for (int i = 0; i < len; i++) {
            out[i] = (byte) Integer.parseInt(hex.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }

    private static String buildQuery(Map<String, String> params) {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : params.entrySet()) {
            if (sb.length() > 0) {
                sb.append('&');
            }
            sb.append(e.getKey()).append('=').append(e.getValue());
        }
        return sb.toString();
    }

    static String jsonEscape(String s) {
        if (s == null) {
            return "";
        }
        StringBuilder sb = new StringBuilder(s.length() + 16);
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"': sb.append("\\\""); break;
                case '\\': sb.append("\\\\"); break;
                case '\n': sb.append("\\n"); break;
                case '\r': sb.append("\\r"); break;
                case '\t': sb.append("\\t"); break;
                default:
                    if (c < 0x20) {
                        sb.append(String.format("\\u%04x", (int) c));
                    } else {
                        sb.append(c);
                    }
            }
        }
        return sb.toString();
    }
}
