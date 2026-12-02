# 签名服务（unidbg 模拟 libmetasec_ml.so）
#
# 必须用 glibc 基础镜像（Debian），不要用 Alpine。
# unidbg 依赖 glibc 的 JNI 与文件系统行为，musl 下易出现兼容问题。
# 架构无关：unidbg 是纯软件模拟 ARM64 指令，x86_64 宿主机可直接运行。

FROM maven:3.9-eclipse-temurin-8 AS builder

WORKDIR /src

# 先只拷 pom，利用镜像层缓存避免每次改代码都重新拉依赖
COPY pom.xml ./
RUN mvn -B -q dependency:go-offline || true

COPY src ./src
RUN mvn -B -q -DskipTests package

FROM eclipse-temurin:8-jre

RUN apt-get update \
 && apt-get install -y --no-install-recommends curl unzip \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd -g 10001 app \
 && useradd -u 10001 -g app -s /usr/sbin/nologin app

WORKDIR /app

COPY --from=builder /src/target/fq-signer.jar /app/fq-signer.jar

# 预先把 unidbg 的 x86_64 原生库解压到固定目录。
# 不这样做时，scijava NativeLoader 会先失败 System.loadLibrary，再把库解到
# java.io.tmpdir 后二次加载；而 /app/tmp 常被挂成 tmpfs（默认 noexec），
# 会导致 UnsatisfiedLinkError: no unicorn_java in java.library.path。
RUN mkdir -p /app/nativelib/linux-x86-64
WORKDIR /app/nativelib
# JNI、JNA 桥接库及 Keystone/Capstone 目标库都预解到固定目录，
# 避免运行时从可能禁止执行的临时目录加载原生库。
RUN unzip -j -o /app/fq-signer.jar 'natives/linux_64/*.so' \
 && unzip -j -o /app/fq-signer.jar 'linux-x86-64/*.so' -d /app/nativelib/linux-x86-64 \
 && unzip -j -o /app/fq-signer.jar 'com/sun/jna/linux-x86-64/*.so' \
 && test -s /app/nativelib/linux-x86-64/libkeystone.so \
 && test -s /app/nativelib/linux-x86-64/libcapstone.so \
 && test -s /app/nativelib/libjnidispatch.so \
 && ls -l /app/nativelib

WORKDIR /app

# unidbg 运行期会把 Android .so/.bin 解到临时目录，并创建 rootfs 目录。
# TempFileUtils 不读 TMPDIR，临时路径由 JVM 的 java.io.tmpdir 决定，
# 所以在 ENTRYPOINT 里用 -Djava.io.tmpdir 显式指定，避免落到只读目录。
ENV TZ=Asia/Shanghai \
    PORT=9999 \
    THREADS=4 \
    TMPDIR=/app/tmp

RUN mkdir -p /app/tmp && chown -R app:app /app

USER app

EXPOSE 9999

HEALTHCHECK --interval=30s --timeout=10s --start-period=90s --retries=5 \
    CMD curl -fsS http://127.0.0.1:9999/api/fq-signature/health || exit 1

# unidbg + 模拟器常驻内存，默认堆给足，避免加载 .so 时 OOM
# Keystone 直接调用 extractFromResourcePath，必须让文件资源目录排在 jar 前面，
# JNA 才会返回已有 .so 的路径，而不是重新解压到临时目录。
ENTRYPOINT ["java", "-Xmx1g", "-XX:+UseSerialGC", "-Djava.io.tmpdir=/app/tmp", "-Djava.library.path=/app/nativelib", "-Djna.boot.library.path=/app/nativelib", "-Djna.library.path=/app/nativelib/linux-x86-64", "-cp", "/app/nativelib:/app/fq-signer.jar", "com.fqsigner.Main"]
