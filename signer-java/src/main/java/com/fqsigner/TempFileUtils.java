package com.fqsigner;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/**
 * 把 classpath 内的资源复制到临时文件，供 unidbg 按普通文件路径访问。
 *
 * 替代原版对 Spring ClassPathResource / DigestUtils / StreamUtils
 * 与 commons-io 的依赖，仅用 JDK 实现。
 */
public final class TempFileUtils {

    private static final Map<String, File> TEMP_FILES = new ConcurrentHashMap<>();

    private TempFileUtils() {}

    /**
     * 获取临时文件；不存在则从 classpath 复制。
     *
     * @param classpathFile classpath 下的资源路径（不含前导 /）
     * @return 临时文件，失败返回 null
     */
    public static File getTempFile(String classpathFile) {
        String key = cacheKey(classpathFile);
        File cached = TEMP_FILES.get(key);
        if (cached != null && cached.exists()) {
            return cached;
        }

        try (InputStream is = openResource(classpathFile)) {
            if (is == null) {
                Log.error("资源文件不存在: {}", classpathFile);
                return null;
            }

            String extension = "";
            int dot = classpathFile.lastIndexOf('.');
            if (dot > 0) {
                extension = classpathFile.substring(dot);
            }

            File tempFile = File.createTempFile("unidbg_", extension);
            tempFile.deleteOnExit();
            try (FileOutputStream fos = new FileOutputStream(tempFile)) {
                byte[] buf = new byte[8192];
                int n;
                while ((n = is.read(buf)) > 0) {
                    fos.write(buf, 0, n);
                }
            }
            TEMP_FILES.put(key, tempFile);
            Log.debug("临时文件创建成功: {} -> {}", classpathFile, tempFile.getAbsolutePath());
            return tempFile;
        } catch (IOException e) {
            Log.error("创建临时文件失败: " + classpathFile, e);
            return null;
        }
    }

    /** 从 classpath 打开资源流。 */
    private static InputStream openResource(String path) {
        String normalized = path.startsWith("/") ? path.substring(1) : path;
        ClassLoader cl = Thread.currentThread().getContextClassLoader();
        if (cl == null) {
            cl = TempFileUtils.class.getClassLoader();
        }
        InputStream is = cl.getResourceAsStream(normalized);
        if (is == null) {
            is = TempFileUtils.class.getClassLoader().getResourceAsStream(normalized);
        }
        return is;
    }

    /** 资源路径的稳定标识（仅用于临时文件缓存键，不涉及安全用途）。 */
    private static String cacheKey(String s) {
        long h = 1125899906842597L;
        for (int i = 0; i < s.length(); i++) {
            h = 31 * h + s.charAt(i);
        }
        return Long.toHexString(h);
    }

    /** 清理全部临时文件。 */
    public static void cleanup() {
        for (File f : TEMP_FILES.values()) {
            try {
                if (f.exists() && !f.delete()) {
                    f.deleteOnExit();
                }
            } catch (Exception e) {
                Log.warn("删除临时文件失败: {}", f.getAbsolutePath());
            }
        }
        TEMP_FILES.clear();
    }
}
