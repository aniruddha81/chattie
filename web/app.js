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
  };

  function toast(msg) {
    el.toast.textContent = msg;
    el.toast.classList.remove('hidden');
    setTimeout(function () { el.toast.classList.add('hidden'); }, 3000);
  }

  function setConnStatus(state) {
    el.connStatus.className = 'conn-status ' + state;
    el.connStatus.title = state === 'online' ? 'Connected' :
      state === 'connecting' ? 'Reconnecting…' : 'Disconnected';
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
      li.textContent = label;

      var meta = document.createElement('span');
      meta.className = 'room-meta';
      meta.textContent = r.room_id;
      li.appendChild(meta);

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
      div.className = 'msg ' + (own ? 'own' : 'other');
      var sender = document.createElement('div');
      sender.className = 'sender';
      sender.textContent = msg.sender_id;
      div.appendChild(sender);
      var text = document.createElement('div');
      text.textContent = msg.content;
      div.appendChild(text);
    }

    div.dataset.roomId = msg.room_id;
    el.messages.appendChild(div);
    if (scroll) el.messages.scrollTop = el.messages.scrollHeight;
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
    if (msg.type === 'message' && msg.room_id === currentRoom) {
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
