package com.fqsigner;

import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 签名服务：把 URL + 请求头交给 unidbg 里加载的 libmetasec_ml.so 生成签名头。
 *
 * 线程安全：unidbg 模拟器非线程安全，所有调用串行化。
 */
public class Signer {

    private final IdleFQ idleFQ;
    private final Object lock = new Object();
    private final FqConfig cfg;

    public Signer(FqConfig cfg) {
        this.cfg = cfg;
        Log.info("正在初始化 unidbg（加载 libmetasec_ml.so）…");
        long t0 = System.currentTimeMillis();
        this.idleFQ = new IdleFQ(false);
        Log.info("unidbg 初始化完成，耗时 {} ms", System.currentTimeMillis() - t0);
    }

    /**
     * 生成签名头。
     *
     * @param url    完整 URL（含查询串）
     * @param header 形如 "k\r\nv\r\nk\r\nv" 的请求头串
     */
    public Map<String, String> sign(String url, String header) {
        String raw;
        synchronized (lock) {
            raw = idleFQ.generateSignature(url, header);
        }
        if (raw == null || raw.isEmpty()) {
            return new LinkedHashMap<>();
        }
        return parseSignature(raw);
    }

    /** 生成签名头（Map 形式，内部转成 \r\n 串）。 */
    public Map<String, String> sign(String url, Map<String, String> headers) {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : headers.entrySet()) {
            sb.append(e.getKey()).append("\r\n").append(e.getValue()).append("\r\n");
        }
        String h = sb.toString();
        if (h.endsWith("\r\n")) {
            h = h.substring(0, h.length() - 2);
        }
        return sign(url, h);
    }

    /**
     * 解析 native 返回的签名字符串。
     *
     * 实际格式是「键一行、值一行」交替：
     *   X-Argus\n<base64>\nX-Gorgon\n8404...\nX-Helios\n...
     * 不是 key=value。早期版本可能是 {k=v, ...}，这里两种都兼容。
     */
    private static Map<String, String> parseSignature(String raw) {
        Map<String, String> out = new LinkedHashMap<>();
        String s = raw.trim();

        // 兼容 {k=v, k=v} 形式
        if (s.startsWith("{") && s.contains("=")) {
            s = s.substring(1);
            if (s.endsWith("}")) {
                s = s.substring(0, s.length() - 1);
            }
            for (String part : s.split(",")) {
                int eq = part.indexOf('=');
                if (eq > 0) {
                    String k = part.substring(0, eq).trim();
                    String v = part.substring(eq + 1).trim();
                    if (!k.isEmpty()) {
                        out.put(k, v);
                    }
                }
            }
            out.remove("X-Soter");
            return out;
        }

        // 主流格式：键值交替行
        String[] lines = s.split("\\r?\\n");
        for (int i = 0; i + 1 < lines.length; i += 2) {
            String key = lines[i].trim();
            String val = lines[i + 1].trim();
            if (key.isEmpty()) {
                continue;
            }
            // 值为空时可能是多行结构，跳过
            out.put(key, val);
        }
        out.remove("X-Soter");
        out.remove("X-Neptune");
        return out;
    }

    public FqConfig config() {
        return cfg;
    }
}
