(function () {
  'use strict';

  var user = null;
  var ws = null;
  var currentRoom = localStorage.getItem('current_room') || 'lobby';
  var rooms = {};
  var reconnectTimer = null;
  var reconnectDelay = 1000;
  var intentionalClose = false;
  var connecting = false;

  var el = {
    sidebar: document.querySelector('.sidebar'),
    sidebarBackdrop: document.getElementById('sidebar-backdrop'),
    menuBtn: document.getElementById('menu-btn'),
    displayName: document.getElementById('display-name'),
    userId: document.getElementById('user-id'),
    renameBtn: document.getElementById('rename-btn'),
    roomList: document.getElementById('room-list'),
    createRoomBtn: document.getElementById('create-room-btn'),
    joinRoomInput: document.getElementById('join-room-input'),
    joinRoomBtn: document.getElementById('join-room-btn'),
    dmInput: document.getElementById('dm-input'),
    dmBtn: document.getElementById('dm-btn'),
    currentRoomTitle: document.getElementById('current-room-title'),
    currentRoomId: document.getElementById('current-room-id'),
    deleteRoomBtn: document.getElementById('delete-room-btn'),
    messages: document.getElementById('messages'),
    messageForm: document.getElementById('message-form'),
    messageInput: document.getElementById('message-input'),
    toast: document.getElementById('toast'),
    connStatus: document.getElementById('conn-status'),
    suggest: document.getElementById('suggest'),
    profileAvatar: document.getElementById('profile-avatar'),
  };

  var BOT_ID = 'PI-AI';
  var lightState = {};

  // Commands the server understands (Lights.Command, @ai in ws.go). Light commands toggle.
  var COMMANDS = [
    { cmd: '/red', light: 'red' },
    { cmd: '/green', light: 'green' },
    { cmd: '/blue', light: 'blue' },
    { cmd: '/yellow', light: 'yellow' },
    { cmd: '/all' },
    { cmd: '@ai', ai: true, desc: 'Ask Pi-AI anything; it can switch the lights too' },
  ];

  function anyLightOn() {
    return Object.keys(lightState).some(function (k) { return lightState[k]; });
  }

  // Says what running the toggle does right now.
  function toggleDesc(c) {
    if (c.light) return 'Toggle the ' + c.light + ' light: turns it ' + (lightState[c.light] ? 'off' : 'on');
    return 'Toggle every light: turns them all ' + (anyLightOn() ? 'off' : 'on');
  }

  function hue(id) {
    var h = 0;
    for (var i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) % 360;
    return h;
  }

  function makeAvatar(id, isAI) {
    var a = document.createElement('div');
    a.className = 'avatar' + (isAI ? ' ai' : '');
    if (isAI) {
      a.textContent = 'AI';
    } else {
      a.textContent = (id || '?').slice(0, 2);
      a.style.setProperty('--hue', hue(id || ''));
    }
    return a;
  }

  function fmtTime(sec) {
    var d = sec ? new Date(sec * 1000) : new Date();
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }

  function toast(msg) {
    el.toast.textContent = msg;
    el.toast.classList.remove('hidden');
    setTimeout(function () { el.toast.classList.add('hidden'); }, 3000);
  }

  function setConnStatus(state) {
    el.connStatus.className = 'conn-status ' + state;
    var label = state === 'online' ? 'Live' : state === 'connecting' ? 'Reconnecting' : 'Offline';
    el.connStatus.title = label;
    el.connStatus.querySelector('.conn-text').textContent = label;
  }

  function openSidebar() {
    el.sidebar.classList.add('open');
    el.sidebarBackdrop.classList.remove('hidden');
    el.sidebarBackdrop.classList.add('visible');
  }

  function closeSidebar() {
    el.sidebar.classList.remove('open');
    el.sidebarBackdrop.classList.add('hidden');
    el.sidebarBackdrop.classList.remove('visible');
  }

  function isMobile() {
    return window.matchMedia('(max-width: 768px)').matches;
  }

  function api(method, path, body) {
    var opts = { method: method, headers: { 'Content-Type': 'application/json' } };
    if (body) opts.body = JSON.stringify(body);
    return fetch(path, opts).then(function (r) {
      if (!r.ok) {
        return r.json().then(function (e) {
          throw new Error((e && e.error) || 'request failed');
        }).catch(function (err) {
          if (err.message && err.message !== 'request failed') throw err;
          throw new Error('request failed (' + r.status + ')');
        });
      }
      return r.json();
    });
  }

  function register() {
    var savedId = localStorage.getItem('user_id');
    var savedName = localStorage.getItem('display_name');
    var body = {};
    if (savedId) body.user_id = savedId;
    if (savedName) body.display_name = savedName;

    return api('POST', '/api/register', body).then(function (u) {
      user = u;
      localStorage.setItem('user_id', u.user_id);
      localStorage.setItem('display_name', u.display_name);
      el.displayName.textContent = u.display_name;
      el.userId.textContent = u.user_id;
      el.profileAvatar.replaceWith(el.profileAvatar = makeAvatar(u.user_id));
      el.profileAvatar.id = 'profile-avatar';
      return u;
    });
  }

  function loadRooms() {
    return api('GET', '/api/rooms?user_id=' + encodeURIComponent(user.user_id)).then(function (list) {
      rooms = { lobby: { room_id: 'lobby', type: 'lobby', name: 'Lobby' } };
      (list || []).forEach(function (r) {
        rooms[r.room_id] = r;
      });
      if (!rooms[currentRoom]) {
        currentRoom = 'lobby';
        localStorage.setItem('current_room', 'lobby');
      }
      renderRoomList();
    });
  }

  function renderRoomList() {
    el.roomList.innerHTML = '';
    var sorted = Object.values(rooms).sort(function (a, b) {
      if (a.type === 'lobby') return -1;
      if (b.type === 'lobby') return 1;
      if (a.type === 'dm' && b.type !== 'dm') return 1;
      if (b.type === 'dm' && a.type !== 'dm') return -1;
      return (b.created_at || 0) - (a.created_at || 0);
    });

    sorted.forEach(function (r) {
      var li = document.createElement('li');
      li.dataset.roomId = r.room_id;
      if (r.room_id === currentRoom) li.classList.add('active');

      var label = r.name || r.room_id;
      if (r.type === 'dm') {
        label = r.name || ('DM ' + r.room_id.replace('dm_', '').slice(0, 8));
      }

      var icon = document.createElement('span');
      icon.className = 'room-icon';
      icon.textContent = r.type === 'dm' ? '@' : '#';
      li.appendChild(icon);

      var name = document.createElement('span');
      name.className = 'room-name';
      name.textContent = label;
      li.appendChild(name);

      if (r.type === 'group') {
        var meta = document.createElement('span');
        meta.className = 'room-meta';
        meta.textContent = r.room_id;
        li.appendChild(meta);
      }

      li.addEventListener('click', function () { switchRoom(r.room_id); });
      el.roomList.appendChild(li);
    });
  }

  function switchRoom(roomId, opts) {
    opts = opts || {};
    currentRoom = roomId;
    localStorage.setItem('current_room', roomId);
    var r = rooms[roomId] || { room_id: roomId, type: 'lobby', name: 'Lobby' };
    el.currentRoomTitle.textContent = r.name || r.room_id;
    el.messageInput.placeholder = 'Message ' + (r.name || r.room_id) + '  (type / for commands)';
    el.currentRoomId.textContent = r.room_id;
    renderRoomList();
    updateDeleteButton();
    loadHistory(roomId);
    if (!opts.keepSidebar && isMobile()) closeSidebar();
  }

  function updateDeleteButton() {
    var r = rooms[currentRoom];
    var show = r && r.type === 'group' && r.created_by === user.user_id;
    el.deleteRoomBtn.classList.toggle('hidden', !show);
  }

  function loadHistory(roomId) {
    el.messages.innerHTML = '';
    var q = '/api/messages?room_id=' + encodeURIComponent(roomId) +
      '&limit=50&user_id=' + encodeURIComponent(user.user_id);
    return api('GET', q)
      .then(function (msgs) {
        if (roomId !== currentRoom) return;
        (msgs || []).forEach(function (m) { appendMessage(m, false); });
        el.messages.scrollTop = el.messages.scrollHeight;
      })
      .catch(function () {
        if (roomId === currentRoom) {
          appendMessage({
            type: 'system',
            sender_id: 'system',
            content: 'Could not load history — will retry on reconnect',
            room_id: roomId,
          }, false);
        }
      });
  }

  function appendMessage(msg, scroll) {
    if (scroll === undefined) scroll = true;
    var div = document.createElement('div');

    if (msg.type === 'system' || msg.sender_id === 'system') {
      div.className = 'msg system';
      div.textContent = msg.content;
    } else {
      var own = msg.sender_id === user.user_id;
      var isAI = msg.sender_id === BOT_ID;
      // Messages from the same sender within 5 minutes stack without a header.
      var prev = el.messages.lastElementChild;
      var grouped = prev && prev.dataset.sender === msg.sender_id &&
        (msg.sent_at || 0) - Number(prev.dataset.time || 0) < 300;
      div.className = 'msg ' + (own ? 'own' : 'other') + (isAI ? ' ai' : '') + (grouped ? ' grouped' : '');
      div.dataset.sender = msg.sender_id;
      div.dataset.time = msg.sent_at || 0;

      div.appendChild(makeAvatar(msg.sender_id, isAI));
      var body = document.createElement('div');
      body.className = 'msg-body';

      var meta = document.createElement('div');
      meta.className = 'msg-meta';
      var sender = document.createElement('span');
      sender.className = 'msg-sender';
      sender.textContent = own ? 'You' : isAI ? 'Pi-AI' : msg.sender_id;
      meta.appendChild(sender);
      if (isAI) {
        var badge = document.createElement('span');
        badge.className = 'ai-badge';
        badge.textContent = 'Bot';
        meta.appendChild(badge);
      }
      var time = document.createElement('time');
      time.className = 'msg-time';
      time.textContent = fmtTime(msg.sent_at);
      meta.appendChild(time);
      body.appendChild(meta);

      var bubble = document.createElement('div');
      bubble.className = 'bubble' + (/^(\/|@ai\b)/i.test(msg.content) ? ' command' : '');
      bubble.textContent = msg.content;
      body.appendChild(bubble);
      div.appendChild(body);
    }

    div.dataset.roomId = msg.room_id;
    var typing = el.messages.querySelector('.typing');
    el.messages.insertBefore(div, typing); // keep the typing indicator last
    if (scroll) el.messages.scrollTop = el.messages.scrollHeight;
  }

  function showTyping() {
    if (el.messages.querySelector('.typing')) return;
    var div = document.createElement('div');
    div.className = 'msg other ai typing';
    div.appendChild(makeAvatar(BOT_ID, true));
    var body = document.createElement('div');
    body.className = 'msg-body';
    body.innerHTML = '<div class="msg-meta"><span class="msg-sender">Pi-AI</span><span class="msg-time">thinking…</span></div>' +
      '<div class="bubble"><span></span><span></span><span></span></div>';
    div.appendChild(body);
    el.messages.appendChild(div);
    el.messages.scrollTop = el.messages.scrollHeight;
  }

  // Shows the reply while Pi-AI is still writing it, in the typing bubble.
  function streamAI(text) {
    showTyping();
    var t = el.messages.querySelector('.typing');
    var atBottom = el.messages.scrollHeight - el.messages.scrollTop - el.messages.clientHeight < 80;
    t.classList.add('streaming');
    t.querySelector('.msg-time').textContent = 'writing…';
    t.querySelector('.bubble').textContent = text;
    if (atBottom) el.messages.scrollTop = el.messages.scrollHeight;
  }

  function hideTyping() {
    var t = el.messages.querySelector('.typing');
    if (t) t.remove();
  }

  function scheduleReconnect() {
    if (intentionalClose || reconnectTimer) return;
    setConnStatus('connecting');
    reconnectTimer = setTimeout(function () {
      reconnectTimer = null;
      connectWS();
    }, reconnectDelay);
    reconnectDelay = Math.min(reconnectDelay * 1.5, 15000);
  }

  function restoreAfterReconnect() {
    return loadRooms().then(function () {
      renderRoomList();
      updateDeleteButton();
      return loadHistory(currentRoom);
    }).catch(function () {
      toast('Reconnected, but failed to reload rooms');
    });
  }

  function connectWS() {
    if (connecting) return;
    if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
      return;
    }

    connecting = true;
    setConnStatus('connecting');
    intentionalClose = false;

    var proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    ws = new WebSocket(proto + '//' + location.host + '/ws?user_id=' + encodeURIComponent(user.user_id));

    ws.onopen = function () {
      connecting = false;
      reconnectDelay = 1000;
      if (reconnectTimer) {
        clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
      setConnStatus('online');
      restoreAfterReconnect();
    };

    ws.onmessage = function (ev) {
      try {
        var msg = JSON.parse(ev.data);
        handleWSMessage(msg);
      } catch (e) { /* ignore bad frames */ }
    };

    ws.onerror = function () {
      connecting = false;
    };

    ws.onclose = function () {
      connecting = false;
      setConnStatus('offline');
      if (!intentionalClose) {
        scheduleReconnect();
      }
    };
  }

  function sendWS(msg) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(msg));
      return true;
    }
    toast('Not connected — reconnecting…');
    scheduleReconnect();
    return false;
  }

  function handleWSMessage(msg) {
    if (msg.type === 'system') {
      handleSystem(msg);
      return;
    }
    if (msg.type === 'lights') {
      updateLights(msg.content);
      return;
    }
    if (msg.type === 'ai_partial') {
      if (msg.room_id === currentRoom) streamAI(msg.content);
      return;
    }
    if (msg.type === 'message' && msg.room_id === currentRoom) {
      if (msg.sender_id === BOT_ID) hideTyping();
      appendMessage(msg);
    }
  }

  function handleSystem(msg) {
    var parts = (msg.content || '').split(':');
    var action = parts[0];

    if (action === 'connected' || action === 'pong') {
      return;
    }

    if (action === 'room_deleted') {
      delete rooms[msg.room_id];
      renderRoomList();
      if (currentRoom === msg.room_id) {
        toast('Room was deleted');
        switchRoom('lobby', { keepSidebar: true });
      }
      return;
    }

    if (action === 'created') {
      var roomId = parts[1];
      var roomName = parts.slice(2).join(':') || ('Room ' + roomId);
      rooms[roomId] = {
        room_id: roomId,
        type: 'group',
        name: roomName,
        created_by: user.user_id,
        created_at: Date.now() / 1000,
      };
      renderRoomList();
      switchRoom(roomId);
      toast('Room created: ' + roomId);
      return;
    }

    if (action === 'joined') {
      var joinedId = parts[1];
      var joinedName = parts.slice(2).join(':') || joinedId;
      rooms[joinedId] = rooms[joinedId] || {
        room_id: joinedId,
        type: 'group',
        name: joinedName,
      };
      if (joinedName) rooms[joinedId].name = joinedName;
      renderRoomList();
      switchRoom(joinedId);
      toast('Joined room ' + joinedId);
      return;
    }

    if (action === 'dm') {
      var dmRoomId = parts[1];
      var targetId = parts[2];
      rooms[dmRoomId] = {
        room_id: dmRoomId,
        type: 'dm',
        name: 'DM with ' + targetId,
      };
      renderRoomList();
      if (msg.sender_id === 'system' && targetId !== user.user_id) {
        // incoming DM invite from the other side — don't force switch if already chatting
        if (currentRoom === 'lobby' || currentRoom === dmRoomId) {
          switchRoom(dmRoomId);
        } else {
          toast('New DM from ' + targetId);
        }
      } else {
        switchRoom(dmRoomId);
        toast('DM with ' + targetId);
      }
      return;
    }

    if (action === 'deleted') {
      delete rooms[msg.room_id];
      renderRoomList();
      switchRoom('lobby', { keepSidebar: true });
      toast('Room deleted');
      return;
    }

    if (action === 'message_failed') {
      toast('Message failed to save — try again');
      return;
    }

    if (msg.room_id === currentRoom && msg.content) {
      if (msg.content.indexOf('Pi-AI is thinking') !== -1) {
        showTyping();
        return;
      }
      if (/^Pi-AI is (busy|offline|not enabled)/.test(msg.content)) hideTyping();
      appendMessage(msg);
    }
  }

  el.messageForm.addEventListener('submit', function (e) {
    e.preventDefault();
    var content = el.messageInput.value.trim();
    if (!content) return;
    if (sendWS({ type: 'message', room_id: currentRoom, content: content })) {
      el.messageInput.value = '';
    }
  });

  // content looks like "red=on green=off"
  function updateLights(content) {
    (content || '').split(' ').forEach(function (pair) {
      var kv = pair.split('=');
      lightState[kv[0]] = kv[1] === 'on';
      var btn = document.querySelector('.light-btn[data-light="' + kv[0] + '"]');
      if (btn) btn.setAttribute('aria-pressed', String(kv[1] === 'on'));
    });
    if (!el.suggest.classList.contains('hidden')) renderSuggest();
  }

  // ---------- command suggestions ("/" and "@") ----------

  var suggestions = [];
  var suggestIndex = 0;

  function matchCommands(value) {
    var v = value.replace(/^\s+/, '').toLowerCase();
    if (v.charAt(0) === '@') {
      return /^@a?i?$/.test(v) ? COMMANDS.filter(function (c) { return c.ai; }) : [];
    }
    if (v.charAt(0) !== '/') return [];
    var words = v.slice(1).split(/\s+/).filter(Boolean);
    return COMMANDS.filter(function (c) {
      if (c.ai) return words.length === 0;
      var cw = c.cmd.slice(1).split(' ');
      // every typed word must start a different word of the command, in order: "/r o" -> "/red on"
      return words.length <= cw.length && words.every(function (w, i) { return cw[i].indexOf(w) === 0; });
    });
  }

  function renderSuggest() {
    suggestions = matchCommands(el.messageInput.value);
    if (!suggestions.length) return closeSuggest();
    if (suggestIndex >= suggestions.length) suggestIndex = 0;

    el.suggest.innerHTML = '<li class="suggest-title" role="presentation">Commands</li>';
    suggestions.forEach(function (c, i) {
      var li = document.createElement('li');
      li.className = 'suggest-item';
      li.id = 'suggest-' + i;
      li.setAttribute('role', 'option');
      li.setAttribute('aria-selected', String(i === suggestIndex));
      if (c.light) li.dataset.light = c.light;

      var icon = document.createElement('span');
      if (c.ai) {
        icon.className = 'suggest-icon';
        icon.textContent = '@';
      } else {
        // one dot per light this command touches, lit if that light is on now
        icon.className = 'suggest-icon';
        (c.light ? [c.light] : ['red', 'green', 'blue', 'yellow']).forEach(function (name) {
          var dot = document.createElement('span');
          dot.className = 'light-dot' + (lightState[name] ? ' on' : '');
          dot.dataset.light = name;
          icon.appendChild(dot);
        });
      }
      li.appendChild(icon);

      var text = document.createElement('span');
      text.className = 'suggest-text';
      var cmd = document.createElement('span');
      cmd.className = 'suggest-cmd';
      cmd.textContent = c.ai ? '@ai <question>' : c.cmd;
      var desc = document.createElement('span');
      desc.className = 'suggest-desc';
      desc.textContent = c.ai ? c.desc : toggleDesc(c);
      text.appendChild(cmd);
      text.appendChild(desc);
      li.appendChild(text);

      if (!c.ai) {
        var on = c.light ? lightState[c.light] : anyLightOn();
        var state = document.createElement('span');
        state.className = 'suggest-state' + (on ? ' on' : '');
        state.textContent = on ? 'On' : 'Off';
        li.appendChild(state);
      }

      li.addEventListener('mousedown', function (e) { e.preventDefault(); }); // keep input focus
      li.addEventListener('click', function () { pickSuggestion(i); });
      el.suggest.appendChild(li);
    });
    el.suggest.classList.remove('hidden');
    el.messageInput.setAttribute('aria-expanded', 'true');
    el.messageInput.setAttribute('aria-activedescendant', 'suggest-' + suggestIndex);
  }

  function closeSuggest() {
    suggestions = [];
    suggestIndex = 0;
    el.suggest.classList.add('hidden');
    el.messageInput.setAttribute('aria-expanded', 'false');
    el.messageInput.removeAttribute('aria-activedescendant');
  }

  function pickSuggestion(i) {
    var c = suggestions[i];
    if (!c) return;
    closeSuggest();
    if (c.ai) {
      el.messageInput.value = '@ai ';
      el.messageInput.focus();
      return;
    }
    if (sendWS({ type: 'message', room_id: currentRoom, content: c.cmd })) {
      el.messageInput.value = '';
    }
  }

  el.messageInput.addEventListener('input', function () {
    suggestIndex = 0;
    renderSuggest();
  });

  el.messageInput.addEventListener('keydown', function (e) {
    if (!suggestions.length) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      var n = suggestions.length;
      suggestIndex = (suggestIndex + (e.key === 'ArrowDown' ? 1 : n - 1)) % n;
      renderSuggest();
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      pickSuggestion(suggestIndex);
    } else if (e.key === 'Escape') {
      closeSuggest();
    }
  });

  el.messageInput.addEventListener('blur', closeSuggest);

  el.userId.addEventListener('click', function () {
    if (!navigator.clipboard) return; // plain http on the LAN is not a secure context everywhere
    navigator.clipboard.writeText(user.user_id).then(function () { toast('User ID copied'); }, function () {});
  });

  // A button just sends the toggle command, so everyone sees who switched it.
  document.querySelectorAll('.light-btn').forEach(function (btn) {
    btn.addEventListener('click', function () {
      sendWS({ type: 'message', room_id: currentRoom, content: '/' + btn.dataset.light });
    });
  });

  el.createRoomBtn.addEventListener('click', function () {
    sendWS({ type: 'create_room', content: '' });
  });

  el.joinRoomBtn.addEventListener('click', function () {
    var id = el.joinRoomInput.value.trim().toUpperCase();
    if (!id) return;
    sendWS({ type: 'join_room', room_id: id });
    el.joinRoomInput.value = '';
  });

  el.dmBtn.addEventListener('click', function () {
    var target = el.dmInput.value.trim().toUpperCase();
    if (!target) return;
    sendWS({ type: 'dm_start', content: target });
    el.dmInput.value = '';
  });

  el.deleteRoomBtn.addEventListener('click', function () {
    if (!confirm('Delete this room permanently?')) return;
    sendWS({ type: 'delete_room', room_id: currentRoom });
  });

  el.renameBtn.addEventListener('click', function () {
    var name = prompt('Display name:', user.display_name);
    if (!name || !name.trim()) return;
    api('PUT', '/api/profile', { user_id: user.user_id, display_name: name.trim() })
      .then(function (u) {
        user.display_name = u.display_name;
        localStorage.setItem('display_name', u.display_name);
        el.displayName.textContent = u.display_name;
        toast('Name updated');
      })
      .catch(function (err) { toast(err.message); });
  });

  el.menuBtn.addEventListener('click', openSidebar);
  el.sidebarBackdrop.addEventListener('click', closeSidebar);

  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState === 'visible') {
      if (!ws || ws.readyState !== WebSocket.OPEN) {
        scheduleReconnect();
      }
    }
  });

  window.addEventListener('online', function () {
    scheduleReconnect();
  });

  setConnStatus('connecting');

  register()
    .then(function () {
      rooms.lobby = { room_id: 'lobby', type: 'lobby', name: 'Lobby' };
      return loadRooms();
    })
    .then(function () {
      switchRoom(currentRoom, { keepSidebar: true });
      connectWS();
    })
    .catch(function (err) {
      setConnStatus('offline');
      toast('Failed to connect: ' + err.message);
      setTimeout(function () { location.reload(); }, 4000);
    });
})();
