package com.fqsigner;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * 极简 JSON 读取工具：只处理本项目需要的「取一个字符串字段 / 取一个 string map」。
 * 完整 JSON 解析交给 Jackson（已在 classpath），这里仅避免在热路径反复建 ObjectMapper。
 */
public final class Json {

    private Json() {}

    /** 取顶层（或任意层级第一个同名）字符串字段。 */
    public static String getString(String json, String field) {
        if (json == null) {
            return null;
        }
        String needle = "\"" + field + "\"";
        int i = json.indexOf(needle);
        if (i < 0) {
            return null;
        }
        int colon = json.indexOf(':', i + needle.length());
        if (colon < 0) {
            return null;
        }
        int p = colon + 1;
        while (p < json.length() && Character.isWhitespace(json.charAt(p))) {
            p++;
        }
        if (p >= json.length() || json.charAt(p) != '"') {
            return null;
        }
        StringBuilder sb = new StringBuilder();
        for (int k = p + 1; k < json.length(); k++) {
            char c = json.charAt(k);
            if (c == '\\' && k + 1 < json.length()) {
                char nx = json.charAt(k + 1);
                switch (nx) {
                    case '"': sb.append('"'); k++; break;
                    case '\\': sb.append('\\'); k++; break;
                    case '/': sb.append('/'); k++; break;
                    case 'n': sb.append('\n'); k++; break;
                    case 't': sb.append('\t'); k++; break;
                    case 'r': sb.append('\r'); k++; break;
                    case 'u':
                        if (k + 6 <= json.length()) {
                            sb.append((char) Integer.parseInt(json.substring(k + 2, k + 6), 16));
                            k += 5;
                        }
                        break;
                    default: sb.append(nx); k++;
                }
                continue;
            }
            if (c == '"') {
                break;
            }
            sb.append(c);
        }
        return sb.toString();
    }

    /** 取指定字段的嵌套对象，解析成 string->string（值非字符串时转字符串）。 */
    public static Map<String, String> getStringMap(String json, String field) {
        Map<String, String> out = new LinkedHashMap<>();
        if (json == null) {
            return out;
        }
        String needle = "\"" + field + "\"";
        int i = json.indexOf(needle);
        if (i < 0) {
            return out;
        }
        int colon = json.indexOf(':', i + needle.length());
        if (colon < 0) {
            return out;
        }
        int p = colon + 1;
        while (p < json.length() && Character.isWhitespace(json.charAt(p))) {
            p++;
        }
        if (p >= json.length() || json.charAt(p) != '{') {
            return out;
        }
        int depth = 0;
        int objStart = p;
        int objEnd = -1;
        for (int k = p; k < json.length(); k++) {
            char c = json.charAt(k);
            if (c == '"') {
                // 跳过字符串
                k++;
                while (k < json.length()) {
                    char d = json.charAt(k);
                    if (d == '\\') {
                        k += 2;
                        continue;
                    }
                    if (d == '"') {
                        break;
                    }
                    k++;
                }
                continue;
            }
            if (c == '{') {
                depth++;
            } else if (c == '}') {
                depth--;
                if (depth == 0) {
                    objEnd = k;
                    break;
                }
            }
        }
        if (objEnd < 0) {
            return out;
        }
        String obj = json.substring(objStart + 1, objEnd);

        // 逐个解析 "key": value
        int k = 0;
        while (k < obj.length()) {
            while (k < obj.length() && obj.charAt(k) != '"') {
                k++;
            }
            if (k >= obj.length()) {
                break;
            }
            int keyStart = k + 1;
            int keyEnd = obj.indexOf('"', keyStart);
            if (keyEnd < 0) {
                break;
            }
            String key = obj.substring(keyStart, keyEnd);
            int c2 = obj.indexOf(':', keyEnd);
            if (c2 < 0) {
                break;
            }
            int v = c2 + 1;
            while (v < obj.length() && Character.isWhitespace(obj.charAt(v))) {
                v++;
            }
            if (v >= obj.length()) {
                break;
            }
            if (obj.charAt(v) == '"') {
                StringBuilder val = new StringBuilder();
                int m = v + 1;
                while (m < obj.length()) {
                    char c = obj.charAt(m);
                    if (c == '\\' && m + 1 < obj.length()) {
                        val.append(obj.charAt(m + 1));
                        m += 2;
                        continue;
                    }
                    if (c == '"') {
                        break;
                    }
                    val.append(c);
                    m++;
                }
                out.put(key, val.toString());
                k = m + 1;
            } else {
                int m = v;
                while (m < obj.length() && obj.charAt(m) != ',' && obj.charAt(m) != '}') {
                    m++;
                }
                out.put(key, obj.substring(v, m).trim());
                k = m;
            }
        }
        return out;
    }

    /** 取指定字段的字符串数组，如 "chapterIds":["1","2"]。 */
    public static List<String> getStringList(String json, String field) {
        List<String> out = new ArrayList<>();
        if (json == null) {
            return out;
        }
        String needle = "\"" + field + "\"";
        int i = json.indexOf(needle);
        if (i < 0) {
            return out;
        }
        int colon = json.indexOf(':', i + needle.length());
        if (colon < 0) {
            return out;
        }
        int p = colon + 1;
        while (p < json.length() && Character.isWhitespace(json.charAt(p))) {
            p++;
        }
        if (p >= json.length() || json.charAt(p) != '[') {
            return out;
        }
        for (int k = p + 1; k < json.length(); k++) {
            char c = json.charAt(k);
            if (c == ']') {
                break;
            }
            if (c != '"') {
                continue;
            }
            StringBuilder item = new StringBuilder();
            int m = k + 1;
            while (m < json.length()) {
                char d = json.charAt(m);
                if (d == '\\' && m + 1 < json.length()) {
                    item.append(json.charAt(m + 1));
                    m += 2;
                    continue;
                }
                if (d == '"') {
                    break;
                }
                item.append(d);
                m++;
            }
            String val = item.toString().trim();
            if (!val.isEmpty()) {
                out.add(val);
            }
            k = m;
        }
        return out;
    }
}
