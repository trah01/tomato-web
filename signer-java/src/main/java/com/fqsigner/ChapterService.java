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
import java.security.MessageDigest;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.zip.GZIPInputStream;

/**
 * 章节内容服务：签名 -> 请求 batch_full -> AES 解密 -> 返回明文。
 */
public class ChapterService {

    private final Signer signer;
    private final FqConfig cfg;
    private final KeyService keyService;

    public ChapterService(Signer signer, FqConfig cfg, KeyService keyService) {
        this.signer = signer;
        this.cfg = cfg;
        this.keyService = keyService;
    }

    /** 取单章正文。返回 null 表示失败。 */
    public String fetchChapter(String bookId, String itemId) throws Exception {
        long ticket = System.currentTimeMillis();
        Map<String, String> params = cfg.batchFullParams(itemId, bookId, false, ticket);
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

        // 先签名，再把签名头合并；签名后不得再改动任何参与签名的头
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
        return extractAndDecrypt(body, itemId);
    }

    private String extractAndDecrypt(String json, String itemId) throws Exception {
        // 轻量解析：找 "itemId":{... 里的 "content":"..."
        String key = "\"" + itemId + "\"";
        int p = json.indexOf(key);
        if (p < 0) {
            Log.warn("响应里没有该章节: {}", itemId);
            return null;
        }
        int c = json.indexOf("\"content\"", p);
        if (c < 0) {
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
                if (nx == '"' || nx == '\\') {
                    sb.append(nx);
                    i++;
                    continue;
                }
                if (nx == 'n') { sb.append('\n'); i++; continue; }
                if (nx == 't') { sb.append('\t'); i++; continue; }
                if (nx == 'r') { sb.append('\r'); i++; continue; }
                if (nx == 'u') {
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
        return decrypt(sb.toString(), keyService.getContentKey());
    }

    /** AES-128-CBC 解密：前 16 字节为 IV。keyHex 为与设备绑定的内容密钥。 */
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
        // 正文可能是 gzip 压缩（compressed_status=1）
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
            } catch (Exception e) {
                // 落到明文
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

    /** 按顺序拼查询串，不做额外编码（与原项目白名单逻辑一致）。 */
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

    /** 用于 JSON 序列化的最小转义。 */
    static String jsonEscape(String s) {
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
