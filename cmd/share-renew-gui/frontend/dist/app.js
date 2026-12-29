(() => {
  const api = () => window.go && window.go.main && window.go.main.App;
  const eventsOn = (name, fn) => {
    if (window.runtime && window.runtime.EventsOn) {
      window.runtime.EventsOn(name, fn);
    }
  };

  const $ = (id) => document.getElementById(id);

  let gfLifetimes = [5, 7, 14, 30, 60, 100, 150];
  let gfLive = false;
  let tiGuestLifetimes = [7, 30, 90];
  let tiAccountLifetimes = [7, 30, 90, 180, 365, 0];

  let activePlatform = "gigafile"; // "gigafile" | "transferit"
  let selectedLifetime = 150;
  let multiMode = "matomete";
  let tiIdentity = "guest"; // "guest" | "account"
  let megaLoggedEmail = "";
  let megaSavedPass = false;
  let historyFilter = "all";
  let historyEntries = [];
  let lastResultUrls = [];
  let fileRows = [];
  let detectedClipURL = "";
  let running = false;

  // Trailing-throttled auto-fit window height to eliminate scrollbars cleanly.
  let fitPending = false;
  let fitTimer = null;
  let fitting = false;

  async function runFitWindow() {
    if (!api() || !api().AdjustWindowHeight) return;
    if (fitting) {
      fitPending = true;
      return;
    }
    const shell = document.querySelector(".shell");
    if (!shell) return;
    const needed = Math.ceil(shell.getBoundingClientRect().height) + 2;
    const delta = needed - window.innerHeight;
    if (Math.abs(delta) <= 2) return;
    fitting = true;
    try {
      const clamped = await api().AdjustWindowHeight(delta);
      document.documentElement.style.overflowY = clamped ? "auto" : "hidden";
      document.body.style.overflowY = clamped ? "auto" : "hidden";
    } catch (_) {
    } finally {
      fitting = false;
      if (fitPending) {
        fitPending = false;
        requestAnimationFrame(runFitWindow);
      }
    }
  }

  function scheduleFitWindow(immediate = false) {
    if (!api() || !api().AdjustWindowHeight) return;
    if (immediate) {
      if (fitTimer) {
        clearTimeout(fitTimer);
        fitTimer = null;
      }
      requestAnimationFrame(runFitWindow);
      return;
    }
    if (fitTimer) return;
    fitTimer = setTimeout(() => {
      fitTimer = null;
      runFitWindow();
    }, 30);
  }

  function applyTheme(theme) {
    document.documentElement.setAttribute("data-theme", theme || "system");
  }

  function detectLocalPlatform(raw) {
    const s = (raw || "").trim();
    if (/^https?:\/\/(?:www\.)?transfer\.it\/t\/[A-Za-z0-9_-]+\/?$/i.test(s)) {
      return "transferit";
    }
    if (/^https?:\/\/\d+\.gigafile\.(?:jp|nu)\/[a-z0-9-]+\/?$/i.test(s)) {
      return "gigafile";
    }
    return "";
  }

  function updatePlatformUI(urlVal) {
    const detected = detectLocalPlatform(urlVal);
    const badge = $("platformBadge");
    if (!detected) {
      badge.classList.add("hidden");
      $("peekBtn").classList.add("hidden");
      return;
    }
    const changed = detected !== activePlatform;
    activePlatform = detected;
    badge.classList.remove("hidden");
    badge.textContent = detected === "transferit" ? "Transfer.it" : "GigaFile";
    badge.classList.toggle("transferit", detected === "transferit");

    const isTI = detected === "transferit";
    $("gfMultiWrap").classList.toggle("hidden", isTI);
    $("tiIdentityWrap").classList.toggle("hidden", !isTI);
    $("tiExtraWrap").classList.toggle("hidden", !isTI);
    $("peekBtn").classList.toggle("hidden", !isTI);
    if (!isTI) $("peekCard").classList.add("hidden");

    if (changed) {
      const list = currentLifetimes();
      selectedLifetime = isTI ? 90 : Math.max(...list);
      renderLifePills();
      scheduleFitWindow(true);
    }
  }

  function updateProxyBadge(rawProxy) {
    const val = (rawProxy || "").trim();
    const badge = $("proxyBadge");
    if (!val) {
      badge.classList.add("hidden");
      return;
    }
    const short = val.replace(/^[a-z0-9]+:\/\//i, "");
    $("proxyBadgeText").textContent = "代理 " + short;
    badge.title = `当前代理: ${val}（点击修改）`;
    badge.classList.remove("hidden");
  }

  function updateMetaBadge() {
    const count = [$("tiTitleInput"), $("tiNewPassInput"), $("tiMsgInput")]
      .filter((el) => el && el.value.trim() !== "").length;
    const badge = $("metaBadge");
    badge.classList.toggle("hidden", count === 0);
    badge.textContent = `已修改 ${count} 项`;
  }

  function currentLifetimes() {
    if (activePlatform === "transferit") {
      return tiIdentity === "account" ? tiAccountLifetimes : tiGuestLifetimes;
    }
    return gfLifetimes;
  }

  function setLifetimeBadge() {
    const dot = $("lifeDot");
    const label = $("lifePillLabel");
    if (!gfLifetimes.length) return;
    const min = Math.min(...gfLifetimes);
    const max = Math.max(...gfLifetimes);
    dot.className = gfLive ? "dot live" : "dot";
    label.textContent = gfLive ? `GigaFile ${min}–${max} 天` : `兜底 ${min}–${max} 天`;
  }

  function renderLifePills() {
    const container = $("lifePills");
    const list = currentLifetimes();
    container.innerHTML = "";
    container.className = "life-grid" + (list.length === 3 ? " cols-3" : list.length === 6 ? " cols-6" : "");

    if (activePlatform === "transferit") {
      $("lifeSectionLabel").textContent = "Transfer.it 新链接保存期限";
      $("lifeSectionHint").textContent = tiIdentity === "account" ? "MEGA 账号支持更长有效期" : "匿名访客默认 90 天";
    } else {
      $("lifeSectionLabel").textContent = "GigaFile 新链接保存期限";
      $("lifeSectionHint").textContent = "默认选中官网当前最大值";
    }

    list.forEach((d) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "life-pill" + (d === selectedLifetime ? " active" : "");
      btn.textContent = d === 0 ? "服务端默认" : `${d} 天`;
      btn.disabled = running;
      btn.onclick = () => {
        selectedLifetime = d;
        renderLifePills();
      };
      container.appendChild(btn);
    });
  }

  function setMultiMode(mode) {
    multiMode = mode === "separate" ? "separate" : "matomete";
    document.querySelectorAll(".seg-btn").forEach((b) => {
      b.classList.toggle("active", b.dataset.multi === multiMode);
    });
  }

  function setIdentity(id) {
    tiIdentity = id === "account" ? "account" : "guest";
    document.querySelectorAll(".seg-btn-id").forEach((b) => {
      b.classList.toggle("active", b.dataset.identity === tiIdentity);
    });
    const list = currentLifetimes();
    if (!list.includes(selectedLifetime)) {
      selectedLifetime = 90;
    }
    renderLifePills();
  }

  function setRunning(on) {
    running = on;
    $("startBtn").disabled = on;
    $("startBtn").textContent = on ? "续期进行中..." : "开始续期";
    $("cancelBtn").classList.toggle("hidden", !on);
    ["urlInput", "pasteBtn", "peekBtn", "keyInput",
      "verifyChk", "keepTempChk", "tiTitleInput", "tiNewPassInput", "tiMsgInput"].forEach((id) => {
      $(id).disabled = on;
    });
    document.querySelectorAll(".seg-btn, .seg-btn-id").forEach((b) => { b.disabled = on; });
    renderLifePills();
  }

  function appendLog(line) {
    const box = $("logBox");
    box.textContent += (box.textContent ? "\n" : "") + line;
    box.scrollTop = box.scrollHeight;
  }

  function renderFiles() {
    const container = $("fileList");
    container.innerHTML = "";
    fileRows.forEach((f) => {
      const chip = document.createElement("div");
      chip.className = "file-chip";
      const name = document.createElement("span");
      name.className = "file-name mono";
      name.textContent = f.name;
      name.title = f.name;
      const state = document.createElement("span");
      state.className = "file-state " + (f.state || "");
      state.textContent = f.detail || "等待中";
      chip.appendChild(name);
      chip.appendChild(state);
      container.appendChild(chip);
    });
  }

  function showError(msg) {
    $("errorText").textContent = msg;
    $("errorPanel").classList.remove("hidden");
    scheduleFitWindow(true);
  }

  function hideError() {
    $("errorPanel").classList.add("hidden");
  }

  let settingsTipTimer = null;

  function showSettingsTip(msg, isError = false) {
    const tip = $("settingsSavedTip");
    if (settingsTipTimer) {
      clearTimeout(settingsTipTimer);
      settingsTipTimer = null;
    }
    tip.textContent = msg;
    tip.classList.toggle("error", isError);
    tip.classList.toggle("success", !isError);
    tip.classList.remove("hidden");
    if (!isError) {
      settingsTipTimer = setTimeout(() => {
        tip.classList.add("hidden");
        settingsTipTimer = null;
      }, 1800);
    }
  }

  function copyWithFeedback(text, btn, defaultText) {
    const done = () => {
      btn.textContent = "已复制 ✓";
      setTimeout(() => { btn.textContent = defaultText; }, 1400);
    };
    if (api() && api().CopyText) {
      api().CopyText(text).then(done).catch(() => {});
    } else if (navigator.clipboard) {
      navigator.clipboard.writeText(text).then(done).catch(() => {});
    }
  }

  function renderMegaStatus() {
    const loggedIn = !!megaLoggedEmail;
    $("megaStatusCard").classList.toggle("hidden", !loggedIn);
    if (loggedIn) {
      $("megaEmailDisplay").textContent = megaLoggedEmail;
      $("megaSaveTip").textContent = megaSavedPass
        ? "当前配置：已明文保存密码（可点击退出登录清除）"
        : "当前配置：仅保存会话 token（不存储明文密码）";
    }
  }

  function renderHistory() {
    $("historyCount").textContent = String(historyEntries.length);
    const list = $("historyList");
    const q = ($("historySearch").value || "").trim().toLowerCase();
    const filtered = historyEntries.filter((entry) => {
      if (historyFilter !== "all" && entry.platform !== historyFilter) return false;
      if (!q) return true;
      if ((entry.original_url || "").toLowerCase().includes(q)) return true;
      if ((entry.title || "").toLowerCase().includes(q)) return true;
      return (entry.items || []).some(
        (it) =>
          (it.name || "").toLowerCase().includes(q) ||
          (it.url || "").toLowerCase().includes(q)
      );
    });

    list.innerHTML = "";
    if (!filtered.length) {
      const empty = document.createElement("div");
      empty.className = "empty-state";
      empty.textContent = q || historyFilter !== "all" ? "没有匹配的历史记录" : "暂无续期记录";
      list.appendChild(empty);
      return;
    }

    filtered.forEach((entry) => {
      const items = entry.items || [];
      const first = items[0] || {};
      const urls = items.map((it) => it.url).filter(Boolean).join("\n");
      const card = document.createElement("div");
      card.className = "history-item";

      const info = document.createElement("div");
      info.className = "history-info";

      const title = document.createElement("div");
      title.className = "history-title";
      const plat = entry.platform === "transferit" ? "[Transfer.it] " : "[GigaFile] ";
      title.textContent = plat + (entry.title || first.name || "已续期文件");

      const url = document.createElement("div");
      url.className = "history-url mono";
      url.textContent = first.url || "";
      url.title = urls;

      const meta = document.createElement("div");
      meta.className = "history-meta";
      const lifeText = entry.lifetime === 0 ? "服务端默认" : `${entry.lifetime || "?"} 天`;
      const dk = first.delkey ? ` · 删除码 ${first.delkey}` : "";
      meta.textContent = `${entry.created_at || ""} · ${lifeText}${dk}`;

      info.appendChild(title);
      info.appendChild(url);
      info.appendChild(meta);

      const copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn secondary sm";
      copyBtn.textContent = "复制";
      copyBtn.onclick = () => copyWithFeedback(urls, copyBtn, "复制");

      card.appendChild(info);
      card.appendChild(copyBtn);
      list.appendChild(card);
    });
  }

  async function refreshGigafileLifetimes() {
    if (!api()) return;
    $("lifeDot").className = "dot";
    $("lifePillLabel").textContent = "刷新中...";
    try {
      const res = await api().RefreshGigafileLifetimes($("setProxyInput").value || "");
      if (res && Array.isArray(res.lifetimes) && res.lifetimes.length) {
        const keep = res.lifetimes.includes(selectedLifetime);
        gfLifetimes = res.lifetimes;
        gfLive = !!res.lifetimes_live;
        if (activePlatform === "gigafile") {
          selectedLifetime = keep ? selectedLifetime : Math.max(...gfLifetimes);
          renderLifePills();
        }
        setLifetimeBadge();
      }
    } catch (_) {
      gfLive = false;
      setLifetimeBadge();
    }
  }

  async function peekCurrentLink() {
    if (!api()) return;
    const raw = ($("urlInput").value || "").trim();
    if (!raw) return;
    hideError();
    $("peekBtn").disabled = true;
    $("peekBtn").textContent = "解析中...";
    try {
      const info = await api().PeekLink(raw, $("setProxyInput").value || "", parseInt($("setTimeoutInput").value, 10) || 15);
      if (info && info.platform === "transferit") {
        $("peekTitle").textContent = info.title || "未命名 Transfer";
        const parts = [`${info.file_count} 文件`];
        if (info.folder_count > 0) parts.push(`${info.folder_count} 文件夹`);
        if (info.total_str) parts.push(info.total_str);
        if (info.has_password) parts.push("已加密 🔒");
        if (info.has_zip) parts.push("ZIP 就绪");
        $("peekMeta").textContent = parts.join(" · ");
        if (info.message) {
          $("peekMessage").textContent = info.message;
          $("peekMessage").classList.remove("hidden");
        } else {
          $("peekMessage").classList.add("hidden");
        }
        $("peekCard").classList.remove("hidden");
        if (!$("tiTitleInput").value && info.title) {
          $("tiTitleInput").placeholder = `保留原标题: ${info.title}`;
        }
        scheduleFitWindow(true);
      }
    } catch (err) {
      showError("解析失败: " + String(err));
    } finally {
      $("peekBtn").disabled = false;
      $("peekBtn").textContent = "解析";
    }
  }

  function switchTab(target) {
    document.querySelectorAll(".tab-btn").forEach((b) => b.classList.toggle("active", b.dataset.tab === target));
    ["renew", "history", "account", "settings"].forEach((t) => {
      $(`tab-${t}`).classList.toggle("hidden", t !== target);
    });
    scheduleFitWindow(true);
  }

  function wireTabs() {
    document.querySelectorAll(".tab-btn").forEach((btn) => {
      btn.onclick = () => switchTab(btn.dataset.tab);
    });
    $("proxyBadge").onclick = () => switchTab("settings");
  }

  function wireControls() {
    $("urlInput").addEventListener("input", (e) => updatePlatformUI(e.target.value));
    $("peekBtn").onclick = peekCurrentLink;

    $("metaToggle").onclick = () => {
      const hidden = $("metaBody").classList.toggle("hidden");
      $("metaArrow").classList.toggle("open", !hidden);
      scheduleFitWindow(true);
    };
    $("advTransferToggle").onclick = () => {
      const hidden = $("advTransferBody").classList.toggle("hidden");
      $("advTransferArrow").classList.toggle("open", !hidden);
      scheduleFitWindow(true);
    };
    ["tiTitleInput", "tiNewPassInput", "tiMsgInput"].forEach((id) => {
      $(id).addEventListener("input", updateMetaBadge);
    });

    document.querySelectorAll(".seg-btn").forEach((b) => {
      b.onclick = () => setMultiMode(b.dataset.multi);
    });
    document.querySelectorAll(".seg-btn-id").forEach((b) => {
      b.onclick = () => setIdentity(b.dataset.identity);
    });
    document.querySelectorAll(".filter-pill").forEach((b) => {
      b.onclick = () => {
        historyFilter = b.dataset.filter;
        document.querySelectorAll(".filter-pill").forEach((x) => x.classList.toggle("active", x === b));
        renderHistory();
      };
    });

    $("refreshBadge").onclick = refreshGigafileLifetimes;

    $("fillClipBtn").onclick = () => {
      if (detectedClipURL) {
        $("urlInput").value = detectedClipURL;
        updatePlatformUI(detectedClipURL);
        if (activePlatform === "transferit") peekCurrentLink();
      }
      $("clipBanner").classList.add("hidden");
      scheduleFitWindow(true);
    };
    $("dismissClipBtn").onclick = () => {
      $("clipBanner").classList.add("hidden");
      scheduleFitWindow(true);
    };

    $("pasteBtn").onclick = async () => {
      if (!api()) return;
      const url = await api().GetClipboardURL();
      if (url) {
        $("urlInput").value = url;
        $("clipBanner").classList.add("hidden");
        updatePlatformUI(url);
        if (activePlatform === "transferit") peekCurrentLink();
        scheduleFitWindow(true);
      } else {
        showError("剪贴板中未检测到有效的 gigafile 或 transfer.it 链接");
      }
    };

    $("logToggle").onclick = () => {
      const hidden = $("logBox").classList.toggle("hidden");
      $("logArrow").textContent = hidden ? "▸" : "▾";
      scheduleFitWindow(true);
    };

    $("copyAllBtn").onclick = () => {
      copyWithFeedback(lastResultUrls.join("\r\n"), $("copyAllBtn"), "复制新链接");
    };

    $("startBtn").onclick = async () => {
      if (running || !api()) return;
      hideError();
      $("resultPanel").classList.add("hidden");
      $("logBox").textContent = "";
      fileRows = [];
      renderFiles();
      $("progressPanel").classList.remove("hidden");
      $("progBar").style.width = "0%";
      $("progBar").className = "prog-fill";
      $("progDot").className = "dot primary";
      $("progLabel").textContent = "正在启动...";
      $("progMeta").textContent = "0%";
      scheduleFitWindow(true);

      const req = {
        url: ($("urlInput").value || "").trim(),
        password: $("keyInput").value || "",
        lifetime: selectedLifetime,
        multi_mode: multiMode,
        proxy: ($("setProxyInput").value || "").trim(),
        timeout: parseInt($("setTimeoutInput").value, 10) || 30,
        verify: $("verifyChk").checked,
        keep_temp: $("keepTempChk").checked,
        temp_dir: $("setTempDir").dataset.raw || "",
        use_zip_fast: $("setZipChk").checked,
        title: ($("tiTitleInput").value || "").trim(),
        message: ($("tiMsgInput").value || "").trim(),
        new_password: $("tiNewPassInput").value || "",
        use_account: tiIdentity === "account",
        gigafile_chunk_mb: parseInt($("setChunkMB").value, 10) || 10,
        gigafile_workers: parseInt($("setWorkers").value, 10) || 8,
      };

      setRunning(true);
      try {
        await api().StartRenew(req);
        updateProxyBadge(req.proxy);
      } catch (err) {
        setRunning(false);
        $("progressPanel").classList.add("hidden");
        showError(String(err));
      }
    };

    $("cancelBtn").onclick = () => {
      if (api()) api().CancelRenew();
      $("progLabel").textContent = "正在取消...";
    };

    $("historySearch").oninput = renderHistory;
    $("clearHistoryBtn").onclick = async () => {
      if (!api() || !historyEntries.length) return;
      await api().ClearHistory();
      historyEntries = [];
      renderHistory();
    };

    $("megaLoginBtn").onclick = async () => {
      if (!api()) return;
      $("megaLoginBtn").disabled = true;
      $("megaLoginMsg").textContent = "登录中...";
      try {
        const res = await api().LoginMega({
          email: ($("megaEmailInput").value || "").trim(),
          password: $("megaPassInput").value || "",
          mfa: ($("megaMfaInput").value || "").trim(),
          proxy: ($("setProxyInput").value || "").trim(),
          save_password: $("megaSavePassChk").checked,
        });
        if (res.mfa_required) {
          $("megaMfaWrap").classList.remove("hidden");
          $("megaLoginMsg").textContent = "请输入二步验证（MFA）验证码后再次点击登录";
          scheduleFitWindow(true);
        } else if (res.ok) {
          megaLoggedEmail = res.email;
          megaSavedPass = $("megaSavePassChk").checked;
          $("megaPassInput").value = "";
          $("megaMfaInput").value = "";
          $("megaMfaWrap").classList.add("hidden");
          $("megaLoginMsg").textContent = "登录成功 ✓";
          renderMegaStatus();
          scheduleFitWindow(true);
        } else {
          $("megaLoginMsg").textContent = res.error || "登录失败";
        }
      } catch (err) {
        $("megaLoginMsg").textContent = String(err);
      } finally {
        $("megaLoginBtn").disabled = false;
      }
    };

    $("megaLogoutBtn").onclick = async () => {
      if (!api()) return;
      await api().LogoutMega();
      megaLoggedEmail = "";
      megaSavedPass = false;
      $("megaLoginMsg").textContent = "已退出登录";
      renderMegaStatus();
      scheduleFitWindow(true);
    };

    $("openTempBtn").onclick = async () => {
      if (!api() || !api().OpenTempDir) return;
      try {
        await api().OpenTempDir($("setTempDir").dataset.raw || "");
        if ($("settingsSavedTip").classList.contains("error")) {
          $("settingsSavedTip").classList.add("hidden");
        }
      } catch (err) {
        showSettingsTip("打开目录失败: " + String(err), true);
      }
    };
    $("pickTempBtn").onclick = async () => {
      if (!api()) return;
      try {
        const dir = await api().PickTempDir();
        if (dir) {
          $("setTempDir").dataset.raw = dir;
          $("setTempDir").value = dir;
        }
      } catch (_) {}
    };
    $("resetTempBtn").onclick = () => {
      $("setTempDir").dataset.raw = "";
      $("setTempDir").value = "";
    };
    $("setTheme").onchange = () => applyTheme($("setTheme").value);

    $("saveSettingsBtn").onclick = async () => {
      if (!api()) return;
      const proxyVal = ($("setProxyInput").value || "").trim();
      const payload = {
        remember_proxy: true,
        proxy: proxyVal,
        auto_clipboard: $("setAutoClip").checked,
        theme: $("setTheme").value || "system",
        timeout: parseInt($("setTimeoutInput").value, 10) || 30,
        verify: $("verifyChk").checked,
        keep_temp: $("keepTempChk").checked,
        temp_dir: $("setTempDir").dataset.raw || "",
        gigafile_multi_mode: multiMode,
        gigafile_chunk_mb: parseInt($("setChunkMB").value, 10) || 10,
        gigafile_workers: parseInt($("setWorkers").value, 10) || 8,
        transferit_use_zip: $("setZipChk").checked,
      };
      try {
        await api().SaveSettings(payload);
        applyTheme(payload.theme);
        updateProxyBadge(proxyVal);
        showSettingsTip("已保存 ✓", false);
      } catch (err) {
        showSettingsTip("保存失败: " + String(err), true);
      }
    };
  }

  function wireEvents() {
    eventsOn("renew:log", appendLog);

    eventsOn("renew:lifetimes", (p) => {
      if (!p || !Array.isArray(p.lifetimes) || !p.lifetimes.length) return;
      gfLifetimes = p.lifetimes;
      gfLive = !!p.lifetimes_live;
      if (activePlatform === "gigafile") {
        if (!gfLifetimes.includes(selectedLifetime)) {
          selectedLifetime = Math.max(...gfLifetimes);
        }
        renderLifePills();
      }
      setLifetimeBadge();
    });

    eventsOn("renew:files", (rows) => {
      fileRows = Array.isArray(rows) ? rows : [];
      renderFiles();
      scheduleFitWindow(true);
    });

    eventsOn("renew:file_state", (upd) => {
      if (!upd || typeof upd.index !== "number") return;
      if (fileRows[upd.index]) {
        if (upd.name) fileRows[upd.index].name = upd.name;
        fileRows[upd.index].state = upd.state;
        fileRows[upd.index].detail = upd.detail;
        renderFiles();
      }
    });

    eventsOn("renew:status", (st) => {
      if (!st) return;
      const pct = Math.max(0, Math.min(100, st.percent || 0));
      $("progBar").style.width = `${pct.toFixed(1)}%`;
      $("progLabel").textContent = st.label || "";
      const parts = [`${pct.toFixed(1)}%`];
      if (st.speed) parts.push(st.speed);
      if (st.current && st.total) parts.push(`${st.current} / ${st.total}`);
      $("progMeta").textContent = parts.join(" · ");
    });

    eventsOn("renew:error", (err) => {
      setRunning(false);
      $("progBar").className = "prog-fill error";
      $("progDot").className = "dot error";
      $("progLabel").textContent = err && err.cancelled ? "已取消" : "续期失败";
      if (err && !err.cancelled && err.message) {
        showError(err.message);
      }
    });

    eventsOn("renew:done", (res) => {
      setRunning(false);
      $("progBar").style.width = "100%";
      $("progBar").className = "prog-fill done";
      $("progDot").className = "dot live";
      $("progLabel").textContent = res.verified ? "全部文件上传并校验完成" : "全部文件上传完成";
      $("progMeta").textContent = "100%";

      const items = Array.isArray(res.results) ? res.results : [];
      lastResultUrls = items.map((it) => it.url).filter(Boolean);
      const lifeText = res.lifetime === 0 ? "服务端默认" : `有效期 ${res.lifetime} 天`;
      $("resultMeta").textContent = `· ${lifeText}`;

      const container = $("resultItems");
      container.innerHTML = "";
      items.forEach((it) => {
        const row = document.createElement("div");
        row.className = "result-row";

        const wrap = document.createElement("div");
        wrap.className = "result-link-wrap";

        const nm = document.createElement("div");
        nm.className = "result-name";
        nm.textContent = (it.name || "") + (it.size ? ` (${it.size})` : "");

        const link = document.createElement("span");
        link.className = "result-url mono";
        link.textContent = it.url || "";
        link.title = it.url || "";

        wrap.appendChild(nm);
        wrap.appendChild(link);
        row.appendChild(wrap);

        if (it.delkey) {
          const dk = document.createElement("span");
          dk.className = "result-delkey";
          dk.appendChild(document.createTextNode("删除码: "));
          const code = document.createElement("code");
          code.className = "mono";
          code.textContent = it.delkey;
          dk.appendChild(code);
          row.appendChild(dk);
        }
        container.appendChild(row);
      });
      $("resultPanel").classList.remove("hidden");
      scheduleFitWindow(true);

      if (Array.isArray(res.history)) {
        historyEntries = res.history;
        renderHistory();
      }
    });
  }

  async function init() {
    wireTabs();
    wireControls();
    wireEvents();
    renderLifePills();

    try {
      const shell = document.querySelector(".shell");
      if (shell && typeof ResizeObserver !== "undefined") {
        const ro = new ResizeObserver(() => scheduleFitWindow());
        ro.observe(shell);
      }
    } catch (_) {}

    if (!api()) return;
    try {
      const payload = await api().Init();
      $("versionBadge").textContent = payload.version || "v1.0.0";
      const s = payload.settings || {};
      $("setAutoClip").checked = s.auto_clipboard !== false;
      $("setTheme").value = s.theme || "system";
      applyTheme(s.theme || "system");
      $("setProxyInput").value = s.proxy || "";
      updateProxyBadge(s.proxy || "");
      $("setTimeoutInput").value = s.timeout || 30;
      $("verifyChk").checked = s.verify !== false;
      $("keepTempChk").checked = !!s.keep_temp;
      $("setZipChk").checked = s.transferit_use_zip !== false;
      $("setTempDir").dataset.raw = s.temp_dir || "";
      $("setTempDir").value = s.temp_dir || "";
      $("setTempDir").placeholder = payload.default_temp_dir || "默认临时目录";
      setMultiMode(s.gigafile_multi_mode || "matomete");
      const setSelectWithCustom = (el, value, label) => {
        const val = String(value);
        if (!Array.from(el.options).some((opt) => opt.value === val)) {
          const opt = document.createElement("option");
          opt.value = val;
          opt.textContent = label;
          el.appendChild(opt);
        }
        el.value = val;
      };
      const rawChunk = parseInt(s.gigafile_chunk_mb, 10);
      const chunkMB = rawChunk > 0 ? Math.min(512, Math.max(1, rawChunk)) : 10;
      setSelectWithCustom($("setChunkMB"), chunkMB, `${chunkMB} MB`);
      const rawWorkers = parseInt(s.gigafile_workers, 10);
      const workers = rawWorkers > 0 ? Math.min(16, Math.max(1, rawWorkers)) : 8;
      setSelectWithCustom($("setWorkers"), workers, String(workers));
      updateMetaBadge();

      if (s.mega_email && s.mega_session) {
        megaLoggedEmail = s.mega_email;
        megaSavedPass = !!s.mega_save_password;
      }
      renderMegaStatus();

      if (Array.isArray(payload.gigafile_lifetimes) && payload.gigafile_lifetimes.length) {
        gfLifetimes = payload.gigafile_lifetimes;
        gfLive = !!payload.gigafile_live;
        selectedLifetime = Math.max(...gfLifetimes);
        renderLifePills();
        setLifetimeBadge();
      }

      historyEntries = Array.isArray(payload.history) ? payload.history : [];
      renderHistory();

      if (payload.clipboard_url) {
        detectedClipURL = payload.clipboard_url;
        $("clipUrlText").textContent = detectedClipURL;
        $("clipBanner").classList.remove("hidden");
      }

      scheduleFitWindow(true);
      refreshGigafileLifetimes();
    } catch (err) {
      showError("初始化失败: " + String(err));
    }
  }

  window.addEventListener("DOMContentLoaded", init);
})();
