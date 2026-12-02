package com.fqsigner;

import java.util.Map;

/**
 * 设备与应用配置。
 * 对应原项目 application.yml 中 fq.api.device 段。
 */
public class FqConfig {

    // 应用常量
    public static final String AID = "1967";
    public static final String VERSION_CODE = "68132";
    public static final String VERSION_NAME = "6.8.1.32";
    public static final String APP_NAME = "novelapp";
    public static final String CHANNEL = "googleplay";
    public static final String BASE_URL = "https://api5-normal-sinfonlineb.fqnovel.com";

    // 设备信息（可通过构造参数覆盖；首六项可在运行时切换）
    private volatile String deviceBrand;
    private volatile String deviceType;
    private volatile String deviceId;
    private volatile String installId;
    private volatile String cdid;
    private volatile String resolution;
    private volatile String dpi;
    private volatile String osVersion;
    private final String osApi;
    private final String romVersion;
    private final String hostAbi;

    public FqConfig(String deviceBrand, String deviceType, String deviceId,
                    String installId, String cdid, String resolution, String dpi,
                    String osVersion, String osApi, String romVersion, String hostAbi) {
        this.deviceBrand = deviceBrand;
        this.deviceType = deviceType;
        this.deviceId = deviceId;
        this.installId = installId;
        this.cdid = cdid;
        this.resolution = resolution;
        this.dpi = dpi;
        this.osVersion = osVersion;
        this.osApi = osApi;
        this.romVersion = romVersion;
        this.hostAbi = hostAbi;
    }

    /** 默认设备（与原项目 application.yml 一致）。 */
    public static FqConfig defaults() {
        // 这些值可与原服务 /api/device/current-config 对照；
        // 优先用环境变量覆盖，便于换设备而无需重新编译。
        return new FqConfig(
                env("FQ_BRAND", "HUAWEI"),
                env("FQ_MODEL", "WLZ-AN00"),
                env("FQ_DEVICE_ID", "670078578733609"),
                env("FQ_INSTALL_ID", "670078579016233"),
                env("FQ_CDID", "5566b484-82f9-4cef-880d-60ca354e6a99"),
                env("FQ_RESOLUTION", "1920*1080"),
                env("FQ_DPI", "480"),
                env("FQ_OS_VERSION", "13"),
                env("FQ_OS_API", "32"),
                env("FQ_ROM", "V433IR+release-keys"),
                env("FQ_HOST_ABI", "arm64-v8a"));
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return (v == null || v.isEmpty()) ? def : v;
    }

    public String cookie() {
        return "store-region=cn-zj; store-region-src=did; install_id=" + installId + ";";
    }

    public String userAgent() {
        return "com.dragon.read.oversea.gp/" + VERSION_CODE
                + " (Linux; U; Android " + osVersion + "; zh_CN; " + deviceType
                + "; Build/" + romVersion.split("\\+")[0]
                + ";tt-ok/3.12.13.4-tiktok)";
    }

    /** 通用 API 参数（registerkey 等接口共用）。 */
    public Map<String, String> commonApiParams(long ticket) {
        Map<String, String> p = new java.util.HashMap<>();
        p.put("iid", installId);
        p.put("device_id", deviceId);
        p.put("ac", "wifi");
        p.put("channel", CHANNEL);
        p.put("aid", AID);
        p.put("app_name", APP_NAME);
        p.put("version_code", VERSION_CODE);
        p.put("version_name", VERSION_NAME);
        p.put("device_platform", "android");
        p.put("os", "android");
        p.put("ssmix", "a");
        p.put("device_type", deviceType);
        p.put("device_brand", deviceBrand);
        p.put("language", "zh");
        p.put("os_api", osApi);
        p.put("os_version", osVersion);
        p.put("manifest_version_code", VERSION_CODE);
        p.put("resolution", resolution);
        p.put("dpi", dpi);
        p.put("update_version_code", VERSION_CODE);
        p.put("_rticket", String.valueOf(ticket));
        p.put("host_abi", hostAbi);
        p.put("dragon_device_type", "phone");
        p.put("pv_player", VERSION_CODE);
        p.put("compliance_status", "0");
        p.put("need_personal_recommend", "1");
        p.put("player_so_load", "1");
        p.put("is_android_pad_screen", "0");
        p.put("rom_version", romVersion);
        p.put("cdid", cdid);
        return p;
    }

    /** 通用请求头。 */
    public Map<String, String> commonHeaders(long ticket) {
        Map<String, String> h = new java.util.HashMap<>();
        h.put("Cookie", cookie());
        h.put("User-Agent", userAgent());
        h.put("Accept", "application/json; charset=utf-8,application/x-protobuf");
        h.put("Accept-Encoding", "gzip");
        h.put("x-xs-from-web", "0");
        h.put("x-ss-req-ticket", String.valueOf(ticket));
        h.put("x-reading-request", ticket + "-" + (int) (Math.random() * 2000000000));
        h.put("x-vc-bdturing-sdk-version", "3.7.2.cn");
        h.put("lc", "101");
        h.put("sdk-version", "2");
        h.put("passport-sdk-version", "50564");
        h.put("x-tt-store-region", "cn-zj");
        h.put("x-tt-store-region-src", "did");
        return h;
    }

    /** batch_full 的查询参数（顺序与真机一致）。 */
    public Map<String, String> batchFullParams(String itemIds, String bookId,
                                               boolean download, long rticket) {
        // 必须与原服务一致使用 HashMap（参数顺序影响签名结果）
        Map<String, String> p = new java.util.HashMap<>();
        p.put("manifest_version_code", VERSION_CODE);
        p.put("_rticket", String.valueOf(rticket));
        p.put("iid", installId);
        p.put("channel", CHANNEL);
        p.put("device_type", deviceType);
        p.put("language", "zh");
        p.put("host_abi", hostAbi);
        p.put("dragon_device_type", "phone");
        p.put("resolution", resolution);
        p.put("update_version_code", VERSION_CODE);
        p.put("cdid", cdid);
        p.put("key_register_ts", "0");
        p.put("pv_player", VERSION_CODE);
        p.put("os_api", osApi);
        p.put("req_type", download ? "0" : "1");
        p.put("dpi", dpi);
        p.put("compliance_status", "0");
        p.put("ac", "wifi");
        p.put("device_id", deviceId);
        p.put("os", "android");
        p.put("os_version", osVersion);
        p.put("version_code", VERSION_CODE);
        p.put("book_id", bookId != null && !bookId.isEmpty() ? bookId : "7276384138653862966");
        p.put("app_name", APP_NAME);
        p.put("version_name", VERSION_NAME);
        p.put("device_brand", deviceBrand);
        p.put("need_personal_recommend", "1");
        p.put("ssmix", "a");
        p.put("player_so_load", "1");
        p.put("item_ids", itemIds);
        p.put("device_platform", "android");
        p.put("is_android_pad_screen", "0");
        p.put("aid", AID);
        p.put("rom_version", romVersion);
        return p;
    }

    /**
     * 运行时切换设备（设备被限流后换新设备继续）。
     *
     * 空值保持原值；osApi / romVersion / hostAbi 来自注册时未覆盖的系统信息，
     * 维持原配置即可。
     */
    public synchronized void updateDevice(String brand, String model, String deviceId,
                                          String installId, String cdid,
                                          String resolution, String dpi, String osVersion) {
        if (notBlank(brand)) this.deviceBrand = brand;
        if (notBlank(model)) this.deviceType = model;
        if (notBlank(deviceId)) this.deviceId = deviceId;
        if (notBlank(installId)) this.installId = installId;
        if (notBlank(cdid)) this.cdid = cdid;
        if (notBlank(resolution)) this.resolution = resolution;
        if (notBlank(dpi)) this.dpi = dpi;
        if (notBlank(osVersion)) this.osVersion = osVersion;
    }

    private static boolean notBlank(String v) {
        return v != null && !v.trim().isEmpty();
    }

    public String getDeviceBrand() { return deviceBrand; }
    public String getDeviceType() { return deviceType; }
    public String getDeviceId() { return deviceId; }
    public String getInstallId() { return installId; }
    public String getCdid() { return cdid; }
    public String getResolution() { return resolution; }
    public String getDpi() { return dpi; }
    public String getOsVersion() { return osVersion; }
    public String getOsApi() { return osApi; }
    public String getRomVersion() { return romVersion; }
    public String getHostAbi() { return hostAbi; }
}
