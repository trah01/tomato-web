package com.fqsigner;

import javax.crypto.Cipher;
import javax.crypto.spec.IvParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.zip.GZIPInputStream;

/**
 * 内容密钥服务：向 /reading/crypt/registerkey 申请与设备绑定的内容解密密钥。
 *
 * 流程：
 *   1. 用主密钥 AES 加密 (deviceId || "0") 生成 content
 *   2. POST 到 registerkey，拿回 data.key
 *   3. 用主密钥解密 data.key，取前 16 字节作为真实内容密钥
 *
 * 内容密钥与设备绑定，换设备必须重新申请。
 */
public class KeyService {

    /** 主密钥（固定常量，见原项目 FqCrypto.REG_KEY）。 */
    private static final String REG_KEY = "ac25c67ddd8f38c1b37a2348828e222e";

    private final Signer signer;
    private final FqConfig cfg;

    private volatile String contentKeyHex;
    private volatile long fetchedAt;
    private static final long TTL_MS = 30 * 60 * 1000L;

    public KeyService(Signer signer, FqConfig cfg) {
        this.signer = signer;
        this.cfg = cfg;
    }

    /** 取当前内容密钥，必要时自动申请。 */
    public synchronized String getContentKey() throws Exception {
        long now = System.currentTimeMillis();
        if (contentKeyHex != null && (now - fetchedAt) < TTL_MS) {
            return contentKeyHex;
        }
        contentKeyHex = fetchKey();
        fetchedAt = now;
        Log.info("内容密钥已更新: {}…", contentKeyHex.substring(0, Math.min(8, contentKeyHex.length())));
        return contentKeyHex;
    }

    /** 强制刷新。 */
    public synchronized void invalidate() {
        contentKeyHex = null;
        fetchedAt = 0;
    }

    /** 直接复用上层设备池已激活的内容密钥，避免同一设备在毫秒内重复请求 registerkey 触发风控。 */
    public synchronized void setContentKey(String hexKey) {
        if (hexKey == null) {
            return;
        }
        String clean = hexKey.trim().toLowerCase();
        if (clean.length() != 32) {
            return;
        }
        for (int i = 0; i < clean.length(); i++) {
            char c = clean.charAt(i);
            if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                return;
            }
        }
        this.contentKeyHex = clean;
        this.fetchedAt = System.currentTimeMillis();
    }

    private String fetchKey() throws Exception {
        // 1. 构造 content = base64(iv || AES(mainKey, deviceId||0))
        String content = newRegisterKeyContent(cfg.getDeviceId(), "0");

        long ticket = System.currentTimeMillis();
        Map<String, String> params = cfg.commonApiParams(ticket);
        String query = buildQuery(params);
        String url = FqConfig.BASE_URL + "/reading/crypt/registerkey?" + query;

        Map<String, String> headers = cfg.commonHeaders(ticket);
        headers.put("Content-Type", "application/json");

        Map<String, String> sig = signer.sign(url, headers);
        Map<String, String> all = new LinkedHashMap<>(headers);
        all.putAll(sig);

        String body = "{\"content\":\"" + content + "\",\"keyver\":1}";
        byte[] raw = httpPost(url, all, body.getBytes(StandardCharsets.UTF_8));
        if (raw.length == 0) {
            throw new IllegalStateException("registerkey 返回空响应");
        }
        String json = unzip(raw);
        Log.debug("registerkey 响应: {}", json.length() > 200 ? json.substring(0, 200) : json);

        String encKey = Json.getString(json, "key");
        if (encKey == null || encKey.isEmpty()) {
            throw new IllegalStateException("registerkey 未返回 key: "
                    + (json.length() > 200 ? json.substring(0, 200) : json));
        }
        // 2. 解密拿真实密钥
        return decryptRegisterKey(encKey);
    }

    /** content = base64(iv + AES-128-CBC(mainKey, deviceId小端8字节 || 0小端8字节)) 。 */
    private static String newRegisterKeyContent(String serverDeviceId, String val) throws Exception {
        byte[] key = hexToBytes(REG_KEY);
        ByteBuffer buf = ByteBuffer.allocate(16);
        buf.order(ByteOrder.LITTLE_ENDIAN);
        buf.putLong(Long.parseLong(serverDeviceId));
        buf.putLong(Long.parseLong(val));
        byte[] plain = buf.array();

        byte[] iv = new byte[16];
        new SecureRandom().nextBytes(iv);

        Cipher c = Cipher.getInstance("AES/CBC/PKCS5Padding");
        c.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new IvParameterSpec(iv));
        byte[] ct = c.doFinal(plain);

        byte[] out = new byte[iv.length + ct.length];
        System.arraycopy(iv, 0, out, 0, 16);
        System.arraycopy(ct, 0, out, 16, ct.length);
        return Base64.getEncoder().encodeToString(out);
    }

    /** 解密 registerkey 返回的 key，取前 16 字节。 */
    private static String decryptRegisterKey(String b64) throws Exception {
        byte[] key = hexToBytes(REG_KEY);
        byte[] raw = Base64.getDecoder().decode(b64);
        byte[] iv = new byte[16];
        System.arraycopy(raw, 0, iv, 0, 16);
        byte[] ct = new byte[raw.length - 16];
        System.arraycopy(raw, 16, ct, 0, ct.length);

        Cipher c = Cipher.getInstance("AES/CBC/PKCS5Padding");
        c.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"), new IvParameterSpec(iv));
        byte[] plain = c.doFinal(ct);
        String hex = toHex(plain);
        return hex.length() >= 32 ? hex.substring(0, 32) : hex;
    }

    // ---- 工具 ----

    private static byte[] httpPost(String urlStr, Map<String, String> headers, byte[] body) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setRequestMethod("POST");
        conn.setDoOutput(true);
        conn.setConnectTimeout(20000);
        conn.setReadTimeout(30000);
        for (Map.Entry<String, String> e : headers.entrySet()) {
            if (e.getValue() != null && !e.getValue().isEmpty()) {
                conn.setRequestProperty(e.getKey(), e.getValue());
            }
        }
        conn.setRequestProperty("Content-Length", String.valueOf(body.length));
        conn.getOutputStream().write(body);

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
                // 落到明文
            }
        }
        return new String(raw, StandardCharsets.UTF_8);
    }

    static byte[] hexToBytes(String hex) {
        int len = hex.length() / 2;
        byte[] out = new byte[len];
        for (int i = 0; i < len; i++) {
            out[i] = (byte) Integer.parseInt(hex.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }

    static String toHex(byte[] b) {
        StringBuilder sb = new StringBuilder(b.length * 2);
        for (byte x : b) {
            sb.append(String.format("%02x", x));
        }
        return sb.toString();
    }

    private static String buildQuery(Map<String, String> p) {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : p.entrySet()) {
            if (sb.length() > 0) {
                sb.append('&');
            }
            sb.append(e.getKey()).append('=').append(e.getValue());
        }
        return sb.toString();
    }
}
