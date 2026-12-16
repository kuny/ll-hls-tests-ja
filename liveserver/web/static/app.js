(() => {
  "use strict";

  const HLS_URL = "/hls/test/index.m3u8";
  const SNAPSHOT_URL = "/live.jpg";
  const API_URL = "/api/experiment";
  const SNAPSHOT_INTERVAL_MS = 1000;
  const STATUS_INTERVAL_MS = 2000;

  const STATE_LABELS = {
    stopped: "停止中",
    starting: "開始処理中…",
    running: "実行中",
    error: "エラー",
  };

  const el = {
    toggle: document.getElementById("experiment-toggle"),
    status: document.getElementById("status"),
    clock: document.getElementById("clock"),
    snapshotView: document.getElementById("snapshot-view"),
    snapshot: document.getElementById("snapshot"),
    placeholder: document.getElementById("snapshot-placeholder"),
    snapshotTime: document.getElementById("snapshot-time"),
    playerView: document.getElementById("player-view"),
    playButton: document.getElementById("play-button"),
    backButton: document.getElementById("back-button"),
  };

  let serverStatus = null; // 直近に取得した実験状態
  let clientError = ""; // 画面側で発生したエラー（通信エラー・再生エラー）
  let toggleBusy = false;
  let snapshotTimer = null;
  let snapshotLoading = false;
  let player = null;
  let playing = false;

  // ---- 状態表示 ----

  function render() {
    let state = "unknown";
    let text = "取得中…";
    if (serverStatus) {
      state = serverStatus.state;
      text = STATE_LABELS[state] || state;
      if (serverStatus.error) text += ": " + serverStatus.error;
    }
    if (clientError) {
      state = "error";
      text = (serverStatus ? (STATE_LABELS[serverStatus.state] || "") + " / " : "") + "エラー: " + clientError;
    }
    el.status.textContent = text;
    el.status.className = "status status-" + state;

    const enabled = !!(serverStatus && serverStatus.enabled);
    if (!toggleBusy) el.toggle.checked = enabled;
    el.toggle.disabled = toggleBusy;
    el.playButton.disabled = !enabled || playing || typeof videojs !== "function";
  }

  function setClientError(msg) {
    clientError = msg || "";
    render();
  }

  function applyStatus(st) {
    serverStatus = st;
    if (st.enabled) startSnapshotPolling();
    else stopSnapshotPolling();
    render();
  }

  async function fetchStatus() {
    try {
      const res = await fetch(API_URL, { cache: "no-store" });
      if (!res.ok) throw new Error("状態取得に失敗しました (HTTP " + res.status + ")");
      applyStatus(await res.json());
      if (clientError.startsWith("サーバー")) setClientError("");
    } catch (err) {
      setClientError("サーバーに接続できません (" + err.message + ")");
    }
  }

  async function setExperiment(enabled) {
    toggleBusy = true;
    render();
    try {
      const res = await fetch(API_URL, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(body.error || "HTTP " + res.status);
      clientError = "";
      if (!enabled) closePlayer();
      applyStatus(body);
    } catch (err) {
      setClientError("実験の" + (enabled ? "開始" : "停止") + "に失敗しました (" + err.message + ")");
    } finally {
      toggleBusy = false;
      render();
    }
  }

  // ---- 静止画 ----

  function loadSnapshot() {
    if (snapshotLoading) return; // 前回の読み込みが終わっていなければスキップ
    snapshotLoading = true;
    const img = new Image();
    img.onload = () => {
      snapshotLoading = false;
      el.snapshot.src = img.src; // 読み込み完了後に差し替えてちらつきを防ぐ
      el.snapshot.hidden = false;
      el.placeholder.hidden = true;
      el.snapshotTime.textContent = "取得: " + formatTime(new Date());
    };
    img.onerror = () => {
      snapshotLoading = false; // 未取得（404）や一時的な失敗は直前の画像を表示したままにする
    };
    img.src = SNAPSHOT_URL + "?t=" + Date.now();
  }

  function startSnapshotPolling() {
    if (snapshotTimer) return;
    loadSnapshot();
    snapshotTimer = setInterval(loadSnapshot, SNAPSHOT_INTERVAL_MS);
  }

  function stopSnapshotPolling() {
    if (!snapshotTimer) return;
    clearInterval(snapshotTimer);
    snapshotTimer = null;
  }

  // ---- 動画プレイヤー ----

  function getPlayer() {
    if (player) return player;
    player = videojs("player", {
      controls: true,
      muted: true,
      preload: "auto",
      liveui: true,
      fill: true,
      html5: {
        vhs: {
          llhls: true,
          // Safari はネイティブ再生の方が LL-HLS に対応しているためそれを使う
          overrideNative: !videojs.browser.IS_SAFARI,
        },
        nativeAudioTracks: false,
        nativeVideoTracks: false,
      },
    });
    player.on("error", () => {
      const e = player.error();
      if (playing) setClientError("再生エラー: " + (e ? e.message || "code " + e.code : "不明なエラー"));
    });
    player.on("playing", () => {
      if (clientError.startsWith("再生エラー")) setClientError("");
    });
    return player;
  }

  function openPlayer() {
    const p = getPlayer();
    playing = true;
    setClientError("");
    el.snapshotView.hidden = true;
    el.playerView.hidden = false;
    el.playButton.hidden = true;
    el.backButton.hidden = false;
    p.src({ src: HLS_URL, type: "application/x-mpegURL" });
    p.one("loadedmetadata", () => {
      if (p.liveTracker && p.liveTracker.isLive()) p.liveTracker.seekToLiveEdge();
    });
    const promise = p.play();
    if (promise && promise.catch) {
      promise.catch((err) => {
        if (playing && err && err.name !== "AbortError") setClientError("再生を開始できません: " + err.message);
      });
    }
    render();
  }

  function closePlayer() {
    if (!playing) return;
    playing = false;
    if (player) {
      player.pause();
      player.reset(); // 読み込みを止めて HLS リクエストを終了する
    }
    el.playerView.hidden = true;
    el.snapshotView.hidden = false;
    el.backButton.hidden = true;
    el.playButton.hidden = false;
    if (clientError.startsWith("再生")) clientError = "";
    render();
  }

  // ---- 時計 ----

  function pad(n, w) {
    return String(n).padStart(w, "0");
  }

  function formatTime(d) {
    return pad(d.getHours(), 2) + ":" + pad(d.getMinutes(), 2) + ":" + pad(d.getSeconds(), 2) + "." + pad(d.getMilliseconds(), 3);
  }

  function tickClock() {
    el.clock.textContent = formatTime(new Date());
    requestAnimationFrame(tickClock);
  }

  // ---- 初期化 ----

  el.toggle.addEventListener("change", () => setExperiment(el.toggle.checked));
  el.playButton.addEventListener("click", openPlayer);
  el.backButton.addEventListener("click", closePlayer);

  if (typeof videojs !== "function") {
    el.playButton.disabled = true;
    setClientError("Video.js を読み込めませんでした");
  }

  requestAnimationFrame(tickClock);
  fetchStatus().then(() => {
    if (!snapshotTimer) loadSnapshot(); // 停止中でも直前の静止画があれば表示する
  });
  setInterval(fetchStatus, STATUS_INTERVAL_MS);
})();
