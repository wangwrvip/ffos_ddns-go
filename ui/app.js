(function () {
  'use strict';

  // 服务商元数据：控制下拉选项与凭据字段标签；与后端 supportedProviders 保持一致。
  var PROVIDERS = {
    alidns: { label: '阿里云 DNS', needsId: true, idLabel: 'AccessKey ID', secretLabel: 'AccessKey Secret' },
    tencentcloud: { label: '腾讯云 DNSPod', needsId: true, idLabel: 'SecretId', secretLabel: 'SecretKey' },
    cloudflare: { label: 'Cloudflare', needsId: false, idLabel: '', secretLabel: 'API Token' },
    huaweicloud: { label: '华为云 DNS', needsId: true, idLabel: 'AccessKey ID', secretLabel: 'Secret Key' }
  };
  var MASK = '******';
  var DEFAULT_INTERVAL = 300;

  var state = {
    config: { intervalSeconds: DEFAULT_INTERVAL, providers: [] },
    interfaces: [],
    status: null,
    logs: [],
    saving: false
  };

  var elements = {
    runningPill: document.getElementById('running-pill'),
    banner: document.getElementById('banner'),
    bannerText: document.getElementById('banner-text'),
    bannerClose: document.getElementById('banner-close'),
    interval: document.getElementById('interval'),
    btnSave: document.getElementById('btn-save'),
    btnSync: document.getElementById('btn-sync'),
    btnAdd: document.getElementById('btn-add'),
    btnClear: document.getElementById('btn-clear'),
    providers: document.getElementById('providers'),
    providersEmpty: document.getElementById('providers-empty'),
    statusMeta: document.getElementById('status-meta'),
    statusList: document.getElementById('status-list'),
    logs: document.getElementById('logs')
  };

  // 创建元素并设置文本；所有服务端内容都通过 textContent 写入，避免 XSS。
  function make(tag, className, text) {
    var node = document.createElement(tag);
    if (className) {
      node.className = className;
    }
    if (text !== undefined && text !== null) {
      node.textContent = String(text);
    }
    return node;
  }

  // 拆分 textarea 内容为去空白后的非空行数组。
  function splitLines(text) {
    return String(text || '').split(/\r?\n/).map(function (line) {
      return line.trim();
    }).filter(function (line) {
      return line.length > 0;
    });
  }

  // 将字符串数组拼回 textarea 文本。
  function joinLines(list) {
    return (Array.isArray(list) ? list : []).join('\n');
  }

  // 显示顶部提示条；type 为 error / success / info。
  function showBanner(message, type) {
    elements.bannerText.textContent = message;
    elements.banner.classList.remove('hidden', 'error', 'success');
    if (type === 'error' || type === 'success') {
      elements.banner.classList.add(type);
    }
  }

  function hideBanner() {
    elements.banner.classList.add('hidden');
  }

  // 统一请求封装：相对路径、解析错误信封、204 返回 null。
  function api(url, options) {
    var opts = Object.assign({ credentials: 'same-origin' }, options || {});
    return fetch(url, opts).then(function (resp) {
      if (resp.status === 204) {
        return null;
      }
      return resp.text().then(function (text) {
        var data = null;
        if (text) {
          try {
            data = JSON.parse(text);
          } catch (e) {
            data = null;
          }
        }
        if (!resp.ok) {
          var message = data && data.error && data.error.message
            ? data.error.message
            : ('请求失败（HTTP ' + resp.status + '）');
          var err = new Error(message);
          err.status = resp.status;
          throw err;
        }
        return data;
      });
    });
  }

  function normalizeIPConfig(raw) {
    var ip = raw || {};
    return {
      enable: !!ip.enable,
      getType: ip.getType === 'url' ? 'url' : 'netInterface',
      netInterface: ip.netInterface || '',
      urls: Array.isArray(ip.urls) ? ip.urls.slice() : [],
      ipv6Reg: ip.ipv6Reg || '',
      domains: Array.isArray(ip.domains) ? ip.domains.slice() : []
    };
  }

  function normalizeConfig(raw) {
    var cfg = raw || {};
    var providers = Array.isArray(cfg.providers) ? cfg.providers : [];
    return {
      intervalSeconds: Number(cfg.intervalSeconds) || DEFAULT_INTERVAL,
      providers: providers.map(function (p) {
        return {
          id: p.id || '',
          name: p.name || '',
          provider: PROVIDERS[p.provider] ? p.provider : 'alidns',
          accessKeyId: p.accessKeyId || '',
          accessKeySecret: p.accessKeySecret || '',
          ttl: Number(p.ttl) || 0,
          ipv4: normalizeIPConfig(p.ipv4),
          ipv6: normalizeIPConfig(p.ipv6)
        };
      })
    };
  }

  // 创建单个输入字段容器（标签 + 控件）。
  function field(labelText, control, hintText) {
    var wrap = make('div', 'field');
    if (labelText) {
      wrap.appendChild(make('label', '', labelText));
    }
    wrap.appendChild(control);
    if (hintText) {
      wrap.appendChild(make('span', 'hint', hintText));
    }
    return wrap;
  }

  // 构建一个协议族（IPv4/IPv6）配置块；所有输入事件直接更新 state。
  function buildFamily(p, ipKey, ip, isIPv6) {
    var box = make('fieldset', 'family');
    box.appendChild(make('legend', '', ipKey === 'ipv4' ? 'IPv4（A 记录）' : 'IPv6（AAAA 记录）'));

    var checkRow = make('label', 'checkbox-row');
    var checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.checked = ip.enable;
    checkbox.addEventListener('change', function () {
      ip.enable = checkbox.checked;
      renderProviders();
    });
    checkRow.appendChild(checkbox);
    checkRow.appendChild(make('span', '', '启用 ' + ipKey.toUpperCase()));
    box.appendChild(checkRow);

    if (!ip.enable) {
      return box;
    }

    var grid = make('div', 'grid');

    var sourceSelect = document.createElement('select');
    [['netInterface', '网卡'], ['url', 'URL 列表']].forEach(function (item) {
      var opt = document.createElement('option');
      opt.value = item[0];
      opt.textContent = item[1];
      sourceSelect.appendChild(opt);
    });
    sourceSelect.value = ip.getType;
    sourceSelect.addEventListener('change', function () {
      ip.getType = sourceSelect.value;
      renderProviders();
    });
    grid.appendChild(field('获取方式', sourceSelect));

    if (ip.getType === 'netInterface') {
      var ifaceSelect = document.createElement('select');
      var autoOpt = document.createElement('option');
      autoOpt.value = '';
      autoOpt.textContent = '自动（全部网卡）';
      ifaceSelect.appendChild(autoOpt);
      state.interfaces.forEach(function (iface) {
        var opt = document.createElement('option');
        opt.value = iface.name;
        opt.textContent = iface.name + (iface.addresses && iface.addresses.length
          ? '（' + iface.addresses.join(', ') + '）' : '');
        ifaceSelect.appendChild(opt);
      });
      ifaceSelect.value = ip.netInterface;
      // 已保存的网卡名不在当前列表中时，保留该选项避免被静默清空。
      if (ip.netInterface && ifaceSelect.value !== ip.netInterface) {
        var savedOpt = document.createElement('option');
        savedOpt.value = ip.netInterface;
        savedOpt.textContent = ip.netInterface + '（当前未检测到）';
        ifaceSelect.appendChild(savedOpt);
        ifaceSelect.value = ip.netInterface;
      }
      ifaceSelect.addEventListener('change', function () {
        ip.netInterface = ifaceSelect.value;
      });
      grid.appendChild(field('网卡', ifaceSelect));
    } else {
      var urlsInput = document.createElement('textarea');
      urlsInput.rows = 2;
      urlsInput.value = joinLines(ip.urls);
      urlsInput.placeholder = '每行一个 URL，例如 https://ip.3322.net';
      urlsInput.addEventListener('input', function () {
        ip.urls = splitLines(urlsInput.value);
      });
      grid.appendChild(field('公网 IP 接口 URL（按顺序尝试）', urlsInput));
    }

    if (isIPv6) {
      var regexInput = document.createElement('input');
      regexInput.type = 'text';
      regexInput.value = ip.ipv6Reg;
      regexInput.placeholder = '例如 ^2409:';
      regexInput.addEventListener('input', function () {
        ip.ipv6Reg = regexInput.value.trim();
      });
      grid.appendChild(field('IPv6 匹配正则（可选）', regexInput, '未匹配时回退使用首个 IPv6 地址'));
    }

    box.appendChild(grid);

    var domainsInput = document.createElement('textarea');
    domainsInput.rows = 2;
    domainsInput.value = joinLines(ip.domains);
    domainsInput.placeholder = '每行一个完整域名，例如 home.example.com';
    domainsInput.addEventListener('input', function () {
      ip.domains = splitLines(domainsInput.value);
    });
    var domainWrap = make('div', 'field');
    domainWrap.style.marginTop = '8px';
    domainWrap.appendChild(make('label', '', '域名列表（每行一个）'));
    domainWrap.appendChild(domainsInput);
    box.appendChild(domainWrap);

    return box;
  }

  // 构建一张服务商配置卡片。
  function buildProviderCard(p, index) {
    var meta = PROVIDERS[p.provider] || PROVIDERS.alidns;
    var card = make('div', 'provider-card');

    var head = make('div', 'provider-head');
    var title = make('span', 'provider-title', p.name || (meta.label + ' #' + (index + 1)));
    var actions = make('div', 'actions');

    var typeSelect = document.createElement('select');
    Object.keys(PROVIDERS).forEach(function (key) {
      var opt = document.createElement('option');
      opt.value = key;
      opt.textContent = PROVIDERS[key].label;
      typeSelect.appendChild(opt);
    });
    typeSelect.value = p.provider;
    typeSelect.addEventListener('change', function () {
      p.provider = typeSelect.value;
      renderProviders();
    });

    var removeBtn = make('button', 'danger', '删除');
    removeBtn.type = 'button';
    removeBtn.addEventListener('click', function () {
      state.config.providers.splice(index, 1);
      renderProviders();
    });

    actions.appendChild(typeSelect);
    actions.appendChild(removeBtn);
    head.appendChild(title);
    head.appendChild(actions);
    card.appendChild(head);

    var grid = make('div', 'grid');

    var nameInput = document.createElement('input');
    nameInput.type = 'text';
    nameInput.value = p.name;
    nameInput.placeholder = '可选，用于区分多条配置';
    nameInput.addEventListener('input', function () {
      p.name = nameInput.value;
    });
    grid.appendChild(field('名称', nameInput));

    if (meta.needsId) {
      var idInput = document.createElement('input');
      idInput.type = 'text';
      idInput.value = p.accessKeyId;
      idInput.placeholder = meta.idLabel;
      idInput.autocomplete = 'off';
      idInput.addEventListener('input', function () {
        p.accessKeyId = idInput.value.trim();
      });
      grid.appendChild(field(meta.idLabel, idInput));
    }

    var secretInput = document.createElement('input');
    secretInput.type = 'password';
    secretInput.value = '';
    secretInput.autocomplete = 'new-password';
    secretInput.placeholder = p.accessKeySecret ? '已设置，留空保持不变' : ('请输入' + meta.secretLabel);
    secretInput.addEventListener('input', function () {
      p.accessKeySecret = secretInput.value.trim();
    });
    grid.appendChild(field(meta.secretLabel, secretInput));

    var ttlInput = document.createElement('input');
    ttlInput.type = 'number';
    ttlInput.min = '0';
    ttlInput.max = '86400';
    ttlInput.step = '1';
    ttlInput.value = String(p.ttl || 0);
    ttlInput.addEventListener('input', function () {
      var value = Number(ttlInput.value);
      p.ttl = isFinite(value) && value > 0 ? Math.floor(value) : 0;
    });
    grid.appendChild(field('TTL（秒，0=服务商默认）', ttlInput));

    card.appendChild(grid);
    card.appendChild(buildFamily(p, 'ipv4', p.ipv4, false));
    card.appendChild(buildFamily(p, 'ipv6', p.ipv6, true));
    return card;
  }

  // 重新渲染全部服务商卡片。
  function renderProviders() {
    elements.providers.replaceChildren();
    state.config.providers.forEach(function (p, index) {
      elements.providers.appendChild(buildProviderCard(p, index));
    });
    elements.providersEmpty.classList.toggle('hidden', state.config.providers.length > 0);
  }

  // 渲染配置区域（间隔 + 服务商列表）。
  function renderConfig() {
    elements.interval.value = String(state.config.intervalSeconds || DEFAULT_INTERVAL);
    renderProviders();
  }

  // 格式化时间为可读的短时间；空值显示破折号。
  function shortTime(value) {
    if (!value) {
      return '—';
    }
    return String(value).replace('T', ' ').slice(0, 19);
  }

  // 渲染同步状态与每个服务商的最近结果。
  function renderStatus() {
    var status = state.status;
    elements.statusList.replaceChildren();
    if (!status) {
      elements.runningPill.textContent = '未获取状态';
      elements.runningPill.className = 'pill';
      elements.statusMeta.textContent = '等待状态…';
      return;
    }
    elements.runningPill.textContent = status.running ? '运行中' : '未运行';
    elements.runningPill.className = 'pill ' + (status.running ? 'ok' : 'err');
    elements.statusMeta.textContent = '同步间隔 ' + status.intervalSeconds + ' 秒 · 上次运行 '
      + shortTime(status.lastRunAt) + ' · 下次运行 ' + shortTime(status.nextRunAt);

    var providers = Array.isArray(status.providers) ? status.providers : [];
    if (providers.length === 0) {
      elements.statusList.appendChild(make('p', 'muted', '暂无服务商状态'));
      return;
    }
    providers.forEach(function (item) {
      var row = make('div', 'status-row');
      row.appendChild(make('strong', '', item.name || (PROVIDERS[item.provider] ? PROVIDERS[item.provider].label : item.provider)));
      var badge = make('span', 'badge ' + (item.ok ? 'ok' : 'err'), item.ok ? '成功' : '失败');
      row.appendChild(badge);
      if (item.ipv4) {
        row.appendChild(make('span', '', 'IPv4: ' + item.ipv4));
      }
      if (item.ipv6) {
        row.appendChild(make('span', '', 'IPv6: ' + item.ipv6));
      }
      row.appendChild(make('span', 'muted', '最近: ' + shortTime(item.lastRunAt)));
      if (item.message) {
        row.appendChild(make('span', 'status-msg', item.message));
      }
      elements.statusList.appendChild(row);
    });
  }

  // 渲染最近日志（服务端已按最新在前返回）。
  function renderLogs() {
    elements.logs.replaceChildren();
    if (!state.logs || state.logs.length === 0) {
      elements.logs.appendChild(make('p', 'muted', '暂无日志'));
      return;
    }
    state.logs.forEach(function (entry) {
      var row = make('div', 'log-row');
      row.appendChild(make('span', 'log-time', shortTime(entry.time)));
      var level = entry.level || 'info';
      row.appendChild(make('span', 'log-level ' + level, level));
      row.appendChild(make('span', 'log-msg', entry.message || ''));
      elements.logs.appendChild(row);
    });
  }

  // 首次加载所有数据。
  function loadAll() {
    return Promise.all([
      api('api/config'),
      api('api/interfaces'),
      api('api/status'),
      api('api/logs')
    ]).then(function (results) {
      state.config = normalizeConfig(results[0] && results[0].config);
      state.interfaces = (results[1] && Array.isArray(results[1].interfaces)) ? results[1].interfaces : [];
      state.status = results[2] || null;
      state.logs = (results[3] && Array.isArray(results[3].logs)) ? results[3].logs : [];
      renderConfig();
      renderStatus();
      renderLogs();
    }).catch(function (err) {
      showBanner('加载失败：' + err.message, 'error');
    });
  }

  // 轮询状态与日志；页面不可见时跳过，避免无意义请求。
  function refreshStatusAndLogs() {
    if (document.hidden) {
      return Promise.resolve();
    }
    return Promise.all([api('api/status'), api('api/logs')]).then(function (results) {
      state.status = results[0] || null;
      state.logs = (results[1] && Array.isArray(results[1].logs)) ? results[1].logs : [];
      renderStatus();
      renderLogs();
    }).catch(function () {
      // 轮询失败保持静默，用户下一次操作或手动刷新会再次提示。
    });
  }

  // 保存配置：发送完整配置，成功后用服务端返回的脱敏配置刷新界面。
  function saveConfig() {
    if (state.saving) {
      return Promise.resolve();
    }
    var interval = Number(elements.interval.value);
    if (!isFinite(interval) || Math.floor(interval) !== interval || interval < 1 || interval > 65535) {
      showBanner('同步间隔必须是 1–65535 之间的整数', 'error');
      return Promise.resolve();
    }
    state.config.intervalSeconds = interval;
    state.saving = true;
    elements.btnSave.disabled = true;
    return api('api/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(state.config)
    }).then(function (data) {
      state.config = normalizeConfig(data && data.config);
      renderConfig();
      showBanner('配置已保存，正在触发同步…', 'success');
      return refreshStatusAndLogs();
    }).catch(function (err) {
      showBanner('保存失败：' + err.message, 'error');
    }).then(function () {
      state.saving = false;
      elements.btnSave.disabled = false;
    });
  }

  // 手动触发同步。
  function triggerSync() {
    elements.btnSync.disabled = true;
    return api('api/sync', { method: 'POST' }).then(function () {
      showBanner('已触发同步，稍后查看状态与日志', 'success');
      setTimeout(function () {
        refreshStatusAndLogs();
      }, 800);
    }).catch(function (err) {
      showBanner('触发同步失败：' + err.message, 'error');
    }).then(function () {
      elements.btnSync.disabled = false;
    });
  }

  // 清空日志。
  function clearLogs() {
    return api('api/logs', { method: 'DELETE' }).then(function () {
      state.logs = [];
      renderLogs();
      showBanner('日志已清空', 'success');
    }).catch(function (err) {
      showBanner('清空日志失败：' + err.message, 'error');
    });
  }

  // 添加一条空的阿里云服务商配置。
  function addProvider() {
    state.config.providers.push({
      id: '',
      name: '',
      provider: 'alidns',
      accessKeyId: '',
      accessKeySecret: '',
      ttl: 0,
      ipv4: { enable: true, getType: 'netInterface', netInterface: '', urls: [], ipv6Reg: '', domains: [] },
      ipv6: { enable: false, getType: 'netInterface', netInterface: '', urls: [], ipv6Reg: '', domains: [] }
    });
    renderProviders();
    var cards = elements.providers.querySelectorAll('.provider-card');
    if (cards.length > 0) {
      cards[cards.length - 1].scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
  }

  elements.interval.addEventListener('input', function () {
    var value = Number(elements.interval.value);
    if (isFinite(value)) {
      state.config.intervalSeconds = Math.floor(value);
    }
  });
  elements.btnSave.addEventListener('click', saveConfig);
  elements.btnSync.addEventListener('click', triggerSync);
  elements.btnClear.addEventListener('click', clearLogs);
  elements.btnAdd.addEventListener('click', addProvider);
  elements.bannerClose.addEventListener('click', hideBanner);

  loadAll();
  setInterval(refreshStatusAndLogs, 5000);
})();
