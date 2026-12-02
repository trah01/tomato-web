package com.fqsigner;

import java.time.LocalTime;
import java.time.format.DateTimeFormatter;

/**
 * 极简日志器，替代 slf4j，避免引依赖。
 * 支持 {} 占位符。
 */
public final class Log {

    private static final DateTimeFormatter FMT = DateTimeFormatter.ofPattern("HH:mm:ss.SSS");
    private static volatile boolean verbose = false;

    private Log() {}

    public static void setVerbose(boolean v) {
        verbose = v;
    }

    public static void debug(String pattern, Object... args) {
        if (verbose) {
            emit("DEBUG", pattern, args);
        }
    }

    public static void info(String pattern, Object... args) {
        emit("INFO", pattern, args);
    }

    public static void warn(String pattern, Object... args) {
        emit("WARN", pattern, args);
    }

    public static void error(String pattern, Object... args) {
        emit("ERROR", pattern, args);
    }

    public static void error(String pattern, Throwable t) {
        emit("ERROR", pattern);
        t.printStackTrace(System.err);
    }

    private static void emit(String level, String pattern, Object... args) {
        String msg = format(pattern, args);
        System.out.println(LocalTime.now().format(FMT) + " [" + level + "] " + msg);
    }

    /** 按 {} 依次替换参数。 */
    private static String format(String pattern, Object... args) {
        if (pattern == null) {
            return "null";
        }
        if (args == null || args.length == 0) {
            return pattern;
        }
        StringBuilder sb = new StringBuilder(pattern.length() + 32);
        int argIdx = 0;
        int i = 0;
        while (i < pattern.length()) {
            int ph = pattern.indexOf("{}", i);
            if (ph < 0 || argIdx >= args.length) {
                sb.append(pattern, i, pattern.length());
                break;
            }
            sb.append(pattern, i, ph);
            sb.append(args[argIdx++] == null ? "null" : args[argIdx - 1].toString());
            i = ph + 2;
        }
        // 剩余参数拼到末尾
        for (; argIdx < args.length; argIdx++) {
            sb.append(' ').append(args[argIdx]);
        }
        return sb.toString();
    }
}
