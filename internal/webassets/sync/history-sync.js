// 跨端阅读历史 Diff 与同步模块：对比本地缓存 (fq-last-read-v1) 与番茄云端进度，始终选取最新记录。
(() => {
  const STORAGE_KEY = "fq-last-read-v1";
  const MS_THRESHOLD = 1e11;
  const SUBSEC_SKEW_MS = 2000;

  function toMs(ts) {
    const n = Number(ts) || 0;
    if (n <= 0) return 0;
    return n < MS_THRESHOLD ? Math.round(n * 1000) : Math.round(n);
  }

  function toSec(ts) {
    const ms = toMs(ts);
    return ms > 0 ? Math.floor(ms / 1000) : 0;
  }

  function validItemId(id) {
    const s = String(id ?? "").trim();
    return s !== "" && s !== "0";
  }

  function defaultStorage() {
    try { return window.localStorage; } catch { return null; }
  }

  function readMap(storage = defaultStorage()) {
    if (!storage) return {};
    try {
      const parsed = JSON.parse(storage.getItem(STORAGE_KEY) || "{}");
      return parsed && typeof parsed === "object" ? parsed : {};
    } catch {
      return {};
    }
  }

  function writeMap(map, storage = defaultStorage()) {
    if (!storage) return;
    try { storage.setItem(STORAGE_KEY, JSON.stringify(map)); } catch {}
  }

  function hasLocalHistory(storage = defaultStorage()) {
    const map = readMap(storage);
    return Object.values(map).some(entry => entry && validItemId(entry.itemId));
  }

  function saveLocalProgress(bookId, patch, storage = defaultStorage()) {
    const id = String(bookId ?? "").trim();
    if (!id || !patch) return null;
    const all = readMap(storage);
    const prev = all[id] || {};
    const next = {
      itemId: validItemId(patch.itemId) ? String(patch.itemId) : (prev.itemId || ""),
      index: typeof patch.index === "number" && patch.index >= 0 ? patch.index : (typeof prev.index === "number" ? prev.index : -1),
      at: patch.at != null ? toMs(patch.at) : (toMs(prev.at) || Date.now()),
      title: patch.title || prev.title || "",
      author: patch.author || prev.author || "",
      cover: patch.cover || prev.cover || "",
      chapterTitle: patch.chapterTitle != null && patch.chapterTitle !== "" ? patch.chapterTitle : (String(patch.itemId) === String(prev.itemId) ? (prev.chapterTitle || "") : ""),
      syncedItemId: patch.syncedItemId != null ? String(patch.syncedItemId) : (prev.syncedItemId || ""),
      syncedAt: patch.syncedAt != null ? toMs(patch.syncedAt) : (toMs(prev.syncedAt) || 0),
    };
    all[id] = next;
    writeMap(all, storage);
    return next;
  }

  function markSynced(bookId, itemId, timestampMs = Date.now(), storage = defaultStorage()) {
    const id = String(bookId ?? "").trim();
    if (!id || !validItemId(itemId)) return;
    const all = readMap(storage);
    const prev = all[id];
    if (!prev) return;
    prev.syncedItemId = String(itemId);
    prev.syncedAt = toMs(timestampMs) || Date.now();
    all[id] = prev;
    writeMap(all, storage);
  }

  function exportLocalRecords(storage = defaultStorage()) {
    const all = readMap(storage);
    const records = [];
    for (const [bookId, rec] of Object.entries(all)) {
      if (!bookId || !rec || !validItemId(rec.itemId)) continue;
      records.push({
        bookId: String(bookId),
        itemId: String(rec.itemId),
        index: typeof rec.index === "number" ? rec.index : -1,
        readTimestamp: toSec(rec.at),
        syncedItemId: rec.syncedItemId ? String(rec.syncedItemId) : "",
        title: rec.title || "",
        author: rec.author || "",
        cover: rec.cover || "",
        chapterTitle: rec.chapterTitle || "",
      });
    }
    return records;
  }

  function findTocIndex(chapters, itemId) {
    if (!Array.isArray(chapters) || !validItemId(itemId)) return -1;
    return chapters.findIndex(c => String(c.itemId) === String(itemId));
  }

  // diffRecord 对比本地与云端单本书阅读进度，返回最新记录及归属方。
  function diffRecord(local, cloud, chapters = null) {
    const hasToc = Array.isArray(chapters) && chapters.length > 0;
    const rawLocalId = local && validItemId(local.itemId) ? String(local.itemId) : "";
    const rawCloudId = cloud && validItemId(cloud.itemId || cloud.lastReadItemId)
      ? String(cloud.itemId || cloud.lastReadItemId)
      : "";

    const lIdx = hasToc ? findTocIndex(chapters, rawLocalId) : (typeof local?.index === "number" ? local.index : -1);
    const cIdx = hasToc ? findTocIndex(chapters, rawCloudId) : -1;

    const lValid = rawLocalId !== "" && (!hasToc || lIdx >= 0);
    const cValid = rawCloudId !== "" && (!hasToc || cIdx >= 0);
    const lMs = lValid ? toMs(local?.at ?? local?.readTimestamp) : 0;
    const cMs = cValid ? toMs(cloud?.readTimestamp ?? cloud?.at) : 0;

    if (!lValid && !cValid) return { winner: "none", itemId: "", index: -1, timestampMs: 0, needUpload: false };
    if (cValid && !lValid) return { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: cMs, needUpload: false };
    if (lValid && !cValid) return { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: lMs, needUpload: true };

    if (rawLocalId === rawCloudId) {
      return {
        winner: "same",
        itemId: rawCloudId,
        index: cIdx >= 0 ? cIdx : lIdx,
        timestampMs: Math.max(lMs, cMs),
        needUpload: false,
      };
    }

    // 三路合并基线：消除手机与电脑系统时钟不一致时的误覆盖
    const syncedId = local?.syncedItemId && validItemId(local.syncedItemId) ? String(local.syncedItemId) : "";
    if (syncedId) {
      if (rawLocalId === syncedId && rawCloudId !== syncedId) {
        return { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: cMs, needUpload: false };
      }
      if (rawCloudId === syncedId && rawLocalId !== syncedId) {
        return { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: lMs, needUpload: true };
      }
    }

    if (cMs > 0 && lMs > 0) {
      if (Math.abs(cMs - lMs) <= SUBSEC_SKEW_MS && cIdx >= 0 && lIdx >= 0 && cIdx !== lIdx) {
        return cIdx > lIdx
          ? { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: cMs, needUpload: false }
          : { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: lMs, needUpload: true };
      }
      return lMs > cMs
        ? { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: lMs, needUpload: true }
        : { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: cMs, needUpload: false };
    }

    if (cMs === 0 && lMs === 0 && cIdx >= 0 && lIdx >= 0) {
      return cIdx >= lIdx
        ? { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: 0, needUpload: false }
        : { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: 0, needUpload: true };
    }
    if (lMs > 0 && cMs === 0) {
      return { winner: "local", itemId: rawLocalId, index: lIdx, timestampMs: lMs, needUpload: true };
    }
    return { winner: "cloud", itemId: rawCloudId, index: cIdx, timestampMs: cMs, needUpload: false };
  }

  async function resolveReaderResume({ bookId, chapters, urlChapterId = "", forceJump = false, loggedIn = false, api, storage = defaultStorage() }) {
    const id = String(bookId ?? "").trim();
    const local = readMap(storage)[id] || null;
    let cloud = null;

    if (loggedIn && typeof api === "function") {
      try {
        const res = await api("/api/account/progress", { cache: "no-store" });
        cloud = (res?.progress || []).find(p => String(p.bookId) === id) || null;
      } catch {}
    }

    const explicitIdx = findTocIndex(chapters, urlChapterId);
    const matchesStaleUrl = validItemId(urlChapterId) && (
      String(urlChapterId) === String(local?.itemId || "") ||
      String(urlChapterId) === String(cloud?.itemId || "")
    );
    if (explicitIdx >= 0 && (forceJump || !matchesStaleUrl)) {
      return {
        winner: "explicit",
        index: explicitIdx,
        itemId: String(chapters[explicitIdx].itemId),
        timestampMs: Date.now(),
        needUpload: true,
        switchedFromLocal: false,
      };
    }

    const diff = diffRecord(local, cloud, chapters);
    if (diff.index >= 0) {
      return {
        ...diff,
        switchedFromLocal: Boolean(local && validItemId(local.itemId) && diff.winner === "cloud" && String(local.itemId) !== String(diff.itemId)),
      };
    }
    return { winner: "none", index: 0, itemId: String(chapters?.[0]?.itemId || ""), timestampMs: 0, needUpload: false, switchedFromLocal: false };
  }

  function reconcileFromBooks(books, decisions = [], storage = defaultStorage()) {
    if (!Array.isArray(books) || !books.length) return;
    const all = readMap(storage);
    const decByBook = new Map((decisions || []).map(d => [String(d.bookId), d]));
    let changed = false;

    for (const book of books) {
      const id = String(book?.bookId ?? "").trim();
      const itemId = String(book?.lastReadItemId ?? "").trim();
      if (!id || !validItemId(itemId)) continue;
      const prev = all[id];
      const dec = decByBook.get(id);
      if (!prev && dec?.winner !== "local") continue;

      const tsMs = toMs(book.readTimestamp) || toMs(prev?.at) || Date.now();
      all[id] = {
        itemId,
        index: dec && typeof dec.index === "number" && dec.index >= 0 ? dec.index : (String(prev?.itemId) === itemId && typeof prev?.index === "number" ? prev.index : -1),
        at: tsMs,
        title: book.title || prev?.title || "",
        author: book.author || prev?.author || "",
        cover: book.cover || prev?.cover || "",
        chapterTitle: book.chapterTitle || prev?.chapterTitle || "",
        syncedItemId: itemId,
        syncedAt: tsMs,
      };
      changed = true;
    }
    if (changed) writeMap(all, storage);
  }

  async function fetchSyncedCollection(api, kind, { signal, storage = defaultStorage() } = {}) {
    const local = exportLocalRecords(storage);
    const result = await api("/api/account/" + kind, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ local }),
      signal,
      cache: "no-store",
    });
    reconcileFromBooks(result?.books || [], result?.decisions || [], storage);
    return result;
  }

  function localHistoryBooks(storage = defaultStorage()) {
    return exportLocalRecords(storage)
      .sort((a, b) => (b.readTimestamp - a.readTimestamp) || a.bookId.localeCompare(b.bookId))
      .map(r => ({
        bookId: r.bookId,
        title: r.title || ("书籍 " + r.bookId),
        author: r.author || "",
        cover: r.cover || "",
        lastReadItemId: r.itemId,
        chapterTitle: r.chapterTitle || (r.index >= 0 ? `第 ${r.index + 1} 章` : ""),
        readTimestamp: r.readTimestamp,
      }));
  }

  window.FQHistorySync = {
    STORAGE_KEY,
    toMs,
    toSec,
    readMap,
    writeMap,
    hasLocalHistory,
    saveLocalProgress,
    markSynced,
    exportLocalRecords,
    diffRecord,
    resolveReaderResume,
    reconcileFromBooks,
    fetchSyncedCollection,
    localHistoryBooks,
  };
})();
