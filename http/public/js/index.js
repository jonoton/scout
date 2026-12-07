let hostname = $(location).attr('host');
let connected = false;
let webSockets = {};
let audioWebSockets = {};
let sharedAudioContext = null;
let audioGainNodes = {};
let audioActiveSources = {};
let audioNextTime = {};
let audioReconnectDelay = {};
let monitorPaused = {};
let monitorAudioEnabled = {};
let monitorHasAudio = {};
let activeMonitors = [];

$(document).ready(function () {
   $.ajaxSetup({
      beforeSend: function (xhr) {
         let jwt = Cookies.get("token");
         if (jwt) {
            xhr.setRequestHeader("Authorization", 'Bearer ' + jwt);
         }
      }
   });

   initGridControls();
   initStreamSettingsModal();
   heartbeat();
});

$(window).on("beforeunload", function () {
   connected = false;
   cleanupWebSockets();
});

const gridColLabels = {
   "auto": "Auto",
   "1": "1 Col",
   "2": "2 Cols",
   "3": "3 Cols",
   "4": "4 Cols"
};

// Grid column layout selection
function initGridControls() {
   let savedCols = localStorage.getItem("scout_grid_cols") || "auto";
   if (!["auto", "1", "2", "3", "4"].includes(String(savedCols))) {
      savedCols = "auto";
   }
   applyGridColumns(savedCols);

   $('.grid-dropdown-item').on('click', function () {
      let cols = $(this).data('cols');
      applyGridColumns(cols);
      localStorage.setItem("scout_grid_cols", cols);
   });
}

function applyGridColumns(cols) {
   let colsStr = String(cols);
   if (!["auto", "1", "2", "3", "4"].includes(colsStr)) {
      colsStr = "auto";
   }

   let container = $('#monitor-container');
   container.removeClass('cols-auto cols-1 cols-2 cols-3 cols-4');
   container.addClass(`cols-${colsStr}`);

   $('.grid-dropdown-item').removeClass('active');
   $(`.grid-dropdown-item[data-cols="${colsStr}"]`).addClass('active');

   let labelText = gridColLabels[colsStr] || "Auto";
   $('#grid-current-label').text(labelText);
}

let heartbeatTimer = null;
let heartbeatXhr = null;
let heartbeatGen = 0;
let connectionState = "connecting";

function scheduleHeartbeat(delayMs) {
   if (heartbeatTimer !== null) {
      clearTimeout(heartbeatTimer);
      heartbeatTimer = null;
   }
   heartbeatTimer = setTimeout(heartbeat, delayMs);
}

function abortHeartbeat() {
   heartbeatGen++;
   if (heartbeatTimer !== null) {
      clearTimeout(heartbeatTimer);
      heartbeatTimer = null;
   }
   if (heartbeatXhr !== null) {
      try {
         heartbeatXhr.abort();
      } catch (e) {}
      heartbeatXhr = null;
   }
}

function setToolbarConnectedVisible(visible) {
   if (visible) {
      $('#grid-dropdown-container').removeClass('d-none').addClass('d-inline-block');
      $('#cameras-filter-container').removeClass('d-none').addClass('d-inline-block');
      $('#memory-body').removeClass('d-none');
   } else {
      $('#grid-dropdown-container').removeClass('d-inline-block').addClass('d-none');
      $('#cameras-filter-container').removeClass('d-inline-block').addClass('d-none');
      $('#memory-body').addClass('d-none');
   }
}

function setConnectionState(state) {
   if (connectionState === state && state !== "connected") {
      return;
   }
   connectionState = state;
   let pill = $('#status-pill');
   pill.removeClass('connecting auth-required disconnected');

   if (state === "connected") {
      $('#status').text("Connected");
      $('#memory').text("Loading RAM...");
      setToolbarConnectedVisible(true);
      $('#login-required-msg, #disconnected-msg').remove();
   } else if (state === "auth-required") {
      pill.addClass('auth-required');
      $('#status').text("Login Required");
      setToolbarConnectedVisible(false);
      $('#monitor-container').html(`
         <div class="empty-cameras" id="login-required-msg">
            <h4>Login Required</h4>
            <p>Sign in to view live cameras and system status.</p>
            <button type="button" class="btn btn-sm btn-primary mt-2" data-toggle="modal" data-target="#login-modal">Login</button>
         </div>
      `);
   } else if (state === "disconnected") {
      pill.addClass('disconnected');
      $('#status').text("Disconnected");
      $('#memory').text("Offline");
      setToolbarConnectedVisible(false);
      $('#monitor-container').html(`
         <div class="empty-cameras" id="disconnected-msg">
            <h4>Disconnected</h4>
            <p>Unable to reach Scout server. Retrying automatically...</p>
         </div>
      `);
   } else {
      pill.addClass('connecting');
      $('#status').text("Connecting...");
      setToolbarConnectedVisible(false);
   }
}

function onLoginAccepted() {
   abortHeartbeat();
   if (!connected) {
      setConnectionState("connecting");
   }
   heartbeat();
}

function onLoggedOut() {
   abortHeartbeat();
   if (connected) {
      cleanup();
      connected = false;
   }
   setConnectionState("auth-required");
   scheduleHeartbeat(2000);
}

// Heartbeat & Connection Loop
function heartbeat() {
   let gen = ++heartbeatGen;
   heartbeatXhr = $.ajax({
      type: "GET",
      url: "heartbeat",
      timeout: 5000,
      error: function (request, error) {
         if (gen !== heartbeatGen) {
            return;
         }
         if (connected) {
            cleanup();
         }
         connected = false;
         if (request.status === 401) {
            authRequired = true;
            Cookies.remove("token");
            if (typeof updateAuthButtons === "function") {
               updateAuthButtons();
            }
            setConnectionState("auth-required");
         } else {
            setConnectionState("disconnected");
         }
      },
      success: function (data) {
         if (gen !== heartbeatGen) {
            return true;
         }
         if (!connected) {
            connected = true;
            initialize();
         }
         return true;
      },
      complete: function () {
         if (gen !== heartbeatGen) {
            return;
         }
         heartbeatXhr = null;
         scheduleHeartbeat(2000);
      }
   });
}

function initialize() {
   setConnectionState("connected");
   getMonitorList();
   getMemory();
}

function cleanup() {
   cleanupWebSockets();
   monitorAudioEnabled = {};
   monitorHasAudio = {};
   $('#monitor-container').empty();
   updateCamerasDropdown([]);
   activeMonitors = [];
}

// Monitor Discovery & Management
function getMonitorList() {
   if (!connected) return;
   $.ajax({
      type: "GET",
      url: "info/list",
      timeout: 5000,
      success: function (data) {
         if (data && data.NameList) {
            syncMonitors(data.NameList);
         }
      },
      complete: function () {
         if (connected) {
            setTimeout(getMonitorList, 5000);
         }
      }
   });
}

// Hidden cameras state persistence
function getHiddenCameras() {
   try {
      let raw = localStorage.getItem("scout_hidden_cameras");
      if (!raw) return [];
      let parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? parsed : [];
   } catch (e) {
      return [];
   }
}

function setHiddenCameras(hiddenList) {
   try {
      localStorage.setItem("scout_hidden_cameras", JSON.stringify(hiddenList));
   } catch (e) {}
}

function isCameraHidden(name) {
   return getHiddenCameras().includes(name);
}

// Per-camera Stream Settings (Resolution & Quality)
const DEFAULT_STREAM_SETTINGS = { width: 640, quality: 50 };

function getAllStreamSettings() {
   try {
      let raw = localStorage.getItem("scout_camera_settings");
      if (!raw) return {};
      let parsed = JSON.parse(raw);
      return typeof parsed === 'object' && parsed !== null ? parsed : {};
   } catch (e) {
      return {};
   }
}

function getStreamSettings(name) {
   let all = getAllStreamSettings();
   let camSettings = all[name] || {};
   let width = parseInt(camSettings.width, 10);
   let quality = parseInt(camSettings.quality, 10);

   if (!width || isNaN(width) || width <= 0) width = DEFAULT_STREAM_SETTINGS.width;
   if (!quality || isNaN(quality) || quality <= 0) quality = DEFAULT_STREAM_SETTINGS.quality;

   return { width, quality };
}

function setStreamSettings(name, width, quality) {
   let all = getAllStreamSettings();
   all[name] = { width: parseInt(width, 10), quality: parseInt(quality, 10) };
   try {
      localStorage.setItem("scout_camera_settings", JSON.stringify(all));
   } catch (e) {}
}

function setAllStreamSettings(width, quality) {
   let all = getAllStreamSettings();
   activeMonitors.forEach(function (name) {
      all[name] = { width: parseInt(width, 10), quality: parseInt(quality, 10) };
   });
   try {
      localStorage.setItem("scout_camera_settings", JSON.stringify(all));
   } catch (e) {}
}

function formatResLabel(width) {
   switch (parseInt(width, 10)) {
      case 320: return "320p";
      case 480: return "480p";
      case 640: return "640p";
      case 960: return "960p";
      case 1280: return "720p";
      case 1920: return "1080p";
      default: return `${width}w`;
   }
}

let currentSettingsCamera = "";

function updateCameraSettingsUI(name) {
   let settings = getStreamSettings(name);
   let resLabel = formatResLabel(settings.width);
   let badgeText = `${resLabel} • ${settings.quality}%`;

   let badge = $(`#${name}-res-badge`);
   badge.text(badgeText);
   badge.attr('title', `Click to adjust resolution & quality (${settings.width}px @ ${settings.quality}%)`);

   if (currentSettingsCamera === name && $('#stream-settings-modal').hasClass('show')) {
      updateStreamSettingsModalUI(name);
   }
}

function restartCameraWebSocket(name) {
   if (monitorPaused[name]) return;
   if (webSockets[name]) {
      try {
         webSockets[name].onclose = null;
         webSockets[name].onerror = null;
         webSockets[name].close();
      } catch (e) {}
      delete webSockets[name];
   }
   createWebSocket(name);
}

function openStreamSettingsModal(name) {
   currentSettingsCamera = name || activeMonitors[0] || "";
   if (!currentSettingsCamera) return;

   // Populate camera selector dropdown
   let select = $('#modal-stream-camera-select');
   select.empty();
   activeMonitors.forEach(function (mon) {
      select.append(`<option value="${mon}" ${mon === currentSettingsCamera ? 'selected' : ''}>${mon}</option>`);
   });

   if (activeMonitors.length <= 1) {
      $('#modal-camera-select-group').addClass('d-none');
   } else {
      $('#modal-camera-select-group').removeClass('d-none');
   }

   updateStreamSettingsModalUI(currentSettingsCamera);
   $('#stream-settings-modal').modal('show');
}

function updateStreamSettingsModalUI(name) {
   currentSettingsCamera = name;
   $('#modal-stream-cam-name').text(name);
   $('#modal-stream-camera-select').val(name);

   let settings = getStreamSettings(name);

   // Update active pills in modal
   $('.modal-res-pills .stream-pill-btn').removeClass('active');
   $(`.modal-res-pills .stream-pill-btn[data-res="${settings.width}"]`).addClass('active');

   $('.modal-quality-pills .stream-pill-btn').removeClass('active');
   $(`.modal-quality-pills .stream-pill-btn[data-quality="${settings.quality}"]`).addClass('active');
}

function initStreamSettingsModal() {
   // Camera selector change inside modal
   $('#modal-stream-camera-select').off('change').on('change', function () {
      let selectedCam = $(this).val();
      updateStreamSettingsModalUI(selectedCam);
   });

   // Resolution pill click inside modal
   $('.modal-res-pills .stream-pill-btn').off('click').on('click', function () {
      let newRes = parseInt($(this).data('res'), 10);
      let cur = getStreamSettings(currentSettingsCamera);
      setStreamSettings(currentSettingsCamera, newRes, cur.quality);
      updateCameraSettingsUI(currentSettingsCamera);
      updateStreamSettingsModalUI(currentSettingsCamera);
      restartCameraWebSocket(currentSettingsCamera);
   });

   // Quality pill click inside modal
   $('.modal-quality-pills .stream-pill-btn').off('click').on('click', function () {
      let newQuality = parseInt($(this).data('quality'), 10);
      let cur = getStreamSettings(currentSettingsCamera);
      setStreamSettings(currentSettingsCamera, cur.width, newQuality);
      updateCameraSettingsUI(currentSettingsCamera);
      updateStreamSettingsModalUI(currentSettingsCamera);
      restartCameraWebSocket(currentSettingsCamera);
   });

   // Apply to all cameras button
   $('#modal-btn-apply-all').off('click').on('click', function () {
      let cur = getStreamSettings(currentSettingsCamera);
      setAllStreamSettings(cur.width, cur.quality);
      activeMonitors.forEach(function (mon) {
         updateCameraSettingsUI(mon);
         restartCameraWebSocket(mon);
      });
      let btn = $(this);
      let orig = btn.text();
      btn.text("Applied!").addClass('btn-info').removeClass('btn-outline-info');
      setTimeout(function () {
         btn.text(orig).addClass('btn-outline-info').removeClass('btn-info');
      }, 1200);
   });

   // Reset default button
   $('#modal-btn-reset-default').off('click').on('click', function () {
      setStreamSettings(currentSettingsCamera, DEFAULT_STREAM_SETTINGS.width, DEFAULT_STREAM_SETTINGS.quality);
      updateCameraSettingsUI(currentSettingsCamera);
      updateStreamSettingsModalUI(currentSettingsCamera);
      restartCameraWebSocket(currentSettingsCamera);
   });
}

function syncMonitors(newList) {
   let isSame = activeMonitors.length === newList.length &&
      activeMonitors.every((val, index) => val === newList[index]);

   let hidden = getHiddenCameras();
   let visibleCount = activeMonitors.filter(n => !hidden.includes(n)).length;

   if (isSame && ($('#monitor-container .camera-card').length === visibleCount)) {
      return;
   }

   activeMonitors = [...newList];
   renderMonitors(activeMonitors);
}

function updateCamerasDropdownState() {
   let hidden = getHiddenCameras();
   let visibleCount = 0;

   activeMonitors.forEach(function (name) {
      let isHidden = hidden.includes(name);
      if (!isHidden) visibleCount++;
      $(`.camera-checkbox[data-monitor="${name}"]`).prop('checked', !isHidden);
   });

   $('#cameras-badge').text(`${visibleCount}/${activeMonitors.length}`);
}

function updateCamerasDropdown(allMonitors) {
   let list = $('#cameras-checkboxes-list');
   list.empty();

   let hidden = getHiddenCameras();
   let visibleCount = 0;

   allMonitors.forEach(function (name) {
      let isHidden = hidden.includes(name);
      if (!isHidden) visibleCount++;

      let itemHtml = `
         <label class="camera-filter-item">
            <input type="checkbox" class="camera-checkbox mr-2" data-monitor="${name}" ${!isHidden ? 'checked' : ''}>
            <span>${name}</span>
         </label>
      `;
      list.append(itemHtml);
   });

   $('#cameras-badge').text(`${visibleCount}/${allMonitors.length}`);

   // Prevent closing dropdown when clicking inside checkbox list
   $('#cameras-checkboxes-list').off('click').on('click', function (e) {
      e.stopPropagation();
   });

   // Bind checkbox change
   $('.camera-checkbox').off('change').on('change', function () {
      let name = $(this).data('monitor');
      let isChecked = $(this).is(':checked');
      if (isChecked) {
         showCamera(name);
      } else {
         hideCamera(name);
      }
   });

   // Bind show all in dropdown
   $('#dropdown-show-all').off('click').on('click', function () {
      showAllCameras();
   });

   // Bind clear all in dropdown
   $('#dropdown-clear-all').off('click').on('click', function () {
      clearAllCameras();
   });
}

function renderSingleCameraCard(name) {
   let isPaused = monitorPaused[name] || false;
   let pauseIcon = isPaused ? '#icon-play' : '#icon-pause';
   let pauseTitle = isPaused ? 'Resume Stream' : 'Pause Stream';
   let pauseClass = isPaused ? 'btn-icon btn-pause is-paused' : 'btn-icon btn-pause';
   let hasAudio = monitorHasAudio[name] || false;
   let isUnmuted = monitorAudioEnabled[name] || false;
   let audioIcon = isUnmuted ? '#icon-volume-on' : '#icon-volume-off';
   let audioTitle = isUnmuted ? 'Mute Audio' : 'Unmute Audio';
   let audioClass = 'btn-icon btn-audio' + (isUnmuted ? ' is-unmuted' : '') + (hasAudio ? '' : ' d-none');
   let settings = getStreamSettings(name);
   let resLabel = formatResLabel(settings.width);
   let badgeText = `${resLabel} • ${settings.quality}%`;

   let cardHtml = `
      <div class="camera-card" id="card-${name}">
         <div class="camera-header">
            <div class="camera-title-group">
               <h5 class="camera-name" title="${name}">${name}</h5>
            </div>
            <div class="camera-badges-group">
               <span class="badge-fps badge-stream-res" id="${name}-res-badge" data-monitor="${name}" title="Click to adjust resolution & quality (${settings.width}px @ ${settings.quality}%)">${badgeText}</span>
               <div class="camera-fps-group" id="${name}-fps-group">
                  <span class="badge-fps fps-idle" id="${name}-reader-fps">In: 0 FPS</span>
                  <span class="badge-fps fps-idle" id="${name}-process-fps">Out: 0 FPS</span>
               </div>
            </div>
            <div class="camera-actions">
               <button type="button" class="${audioClass}" id="${name}-audio-btn" data-monitor="${name}" title="${audioTitle}">
                  <svg id="${name}-audio-icon"><use href="${audioIcon}"></use></svg>
               </button>
               <button type="button" class="btn-icon btn-stream-settings" data-monitor="${name}" title="Stream Settings (Quality & Resolution)">
                  <svg><use href="#icon-settings"></use></svg>
               </button>
               <button type="button" class="${pauseClass}" data-monitor="${name}" title="${pauseTitle}">
                  <svg id="${name}-pause-icon"><use href="${pauseIcon}"></use></svg>
               </button>
               <button type="button" class="btn-icon btn-fullscreen" data-monitor="${name}" title="Toggle Fullscreen">
                  <svg><use href="#icon-fullscreen"></use></svg>
               </button>
               <button type="button" class="btn-icon btn-hide" data-monitor="${name}" title="Hide Camera">
                  <svg><use href="#icon-eye-off"></use></svg>
               </button>
            </div>
         </div>
         <div class="video-viewport" id="${name}-viewport">
            <div id="${name}-spinner" class="spinner-border text-info" style="width: 3.5rem; height: 3.5rem;" role="status">
               <span class="sr-only">Loading stream...</span>
            </div>
            <img id="${name}" class="feed-img d-none" alt="${name} Feed">
         </div>
      </div>
   `;

   let targetIdx = activeMonitors.indexOf(name);
   let inserted = false;
   if (targetIdx !== -1) {
      for (let i = targetIdx + 1; i < activeMonitors.length; i++) {
         let nextCard = $(`#card-${activeMonitors[i]}`);
         if (nextCard.length > 0) {
            $(cardHtml).insertBefore(nextCard);
            inserted = true;
            break;
         }
      }
   }
   if (!inserted) {
      $('#monitor-container').append(cardHtml);
   }
}

function renderAllHiddenState() {
   let container = $('#monitor-container');
   container.html(`
      <div class="empty-cameras" id="all-hidden-msg">
         <h4>All cameras are hidden</h4>
         <p>Use the Cameras filter menu to show cameras, or click below.</p>
         <button type="button" class="btn btn-sm btn-primary btn-show-all-cams mt-2">Show All Cameras</button>
      </div>
   `);
   $('.btn-show-all-cams').off('click').on('click', function () {
      showAllCameras();
   });
}

function renderMonitors(monitorNames) {
   let container = $('#monitor-container');
   cleanupWebSockets();
   container.empty();

   if (!monitorNames || monitorNames.length === 0) {
      container.html(`
         <div class="empty-cameras">
            <h4>No active cameras found</h4>
            <p>Ensure video sources are configured in .config/manage.yaml</p>
         </div>
      `);
      updateCamerasDropdown([]);
      return;
   }

   updateCamerasDropdown(monitorNames);

   let visibleMonitors = monitorNames.filter(name => !isCameraHidden(name));

   if (visibleMonitors.length === 0) {
      renderAllHiddenState();
      return;
   }

   visibleMonitors.forEach(function (name) {
      renderSingleCameraCard(name);
      createWebSocket(name);
      getMonitorInfo(name);
   });

   attachCardEventListeners();
}

function hideCamera(name) {
   let hidden = getHiddenCameras();
   if (!hidden.includes(name)) {
      hidden.push(name);
      setHiddenCameras(hidden);
   }

   if (webSockets[name]) {
      try {
         webSockets[name].close();
      } catch (e) {}
      delete webSockets[name];
   }

   monitorAudioEnabled[name] = false;
   stopAudio(name);

   $(`#card-${name}`).remove();
   updateCamerasDropdownState();

   let visibleCount = activeMonitors.filter(n => !getHiddenCameras().includes(n)).length;
   if (visibleCount === 0 && activeMonitors.length > 0) {
      renderAllHiddenState();
   }
}

function showCamera(name) {
   let hidden = getHiddenCameras();
   let idx = hidden.indexOf(name);
   if (idx !== -1) {
      hidden.splice(idx, 1);
      setHiddenCameras(hidden);
   }

   $('#all-hidden-msg').remove();

   if ($(`#card-${name}`).length === 0) {
      renderSingleCameraCard(name);
      createWebSocket(name);
      getMonitorInfo(name);
      attachCardEventListeners();
   }

   updateCamerasDropdownState();
}

function showAllCameras() {
   setHiddenCameras([]);
   renderMonitors(activeMonitors);
}

function clearAllCameras() {
   setHiddenCameras([...activeMonitors]);
   monitorAudioEnabled = {};
   cleanupWebSockets();
   $('#monitor-container').empty();
   renderAllHiddenState();
   updateCamerasDropdownState();
}

function attachCardEventListeners() {
   // Audio Mute / Unmute Button
   $('.btn-audio').off('click').on('click', function () {
      let name = $(this).data('monitor');
      toggleAudio(name);
   });

   // Settings Button and Badge -> opens Stream Settings Modal
   $('.btn-stream-settings, .badge-stream-res').off('click').on('click', function (e) {
      e.stopPropagation();
      let name = $(this).data('monitor');
      openStreamSettingsModal(name);
   });

   // Pause / Resume Button
   $('.btn-pause').off('click').on('click', function () {
      let name = $(this).data('monitor');
      togglePause(name);
   });

   // Fullscreen Button
   $('.btn-fullscreen').off('click').on('click', function () {
      let name = $(this).data('monitor');
      toggleFullscreen(name);
   });

   // Hide Camera Button
   $('.btn-hide').off('click').on('click', function () {
      let name = $(this).data('monitor');
      hideCamera(name);
   });

   // Show All Cameras buttons
   $('.btn-show-all-cams').off('click').on('click', function () {
      showAllCameras();
   });
}

function togglePause(name) {
   let isPaused = monitorPaused[name] || false;
   let btn = $(`.btn-pause[data-monitor="${name}"]`);
   if (isPaused) {
      // Resume
      monitorPaused[name] = false;
      btn.removeClass('is-paused');
      btn.attr('title', 'Pause Stream');
      $(`#${name}-pause-icon use`).attr('href', '#icon-pause');
      createWebSocket(name);
      if (monitorAudioEnabled[name] && monitorHasAudio[name]) {
         ensureAudioContext(name);
         createAudioWebSocket(name);
      }
   } else {
      // Pause
      monitorPaused[name] = true;
      if (webSockets[name]) {
         webSockets[name].close();
         delete webSockets[name];
      }
      stopAudio(name);
      btn.addClass('is-paused');
      btn.attr('title', 'Resume Stream');
      $(`#${name}-pause-icon use`).attr('href', '#icon-play');
   }
}

function updateAudioButtonUI(name) {
   let isUnmuted = monitorAudioEnabled[name] || false;
   let btn = $(`#${name}-audio-btn`);
   if (isUnmuted) {
      btn.addClass('is-unmuted');
      btn.attr('title', 'Mute Audio');
      $(`#${name}-audio-icon use`).attr('href', '#icon-volume-on');
   } else {
      btn.removeClass('is-unmuted');
      btn.attr('title', 'Unmute Audio');
      $(`#${name}-audio-icon use`).attr('href', '#icon-volume-off');
   }
}

function ensureAudioContext(name) {
   let AudioCtx = window.AudioContext || window.webkitAudioContext;
   if (!AudioCtx) return null;
   if (!sharedAudioContext || sharedAudioContext.state === 'closed') {
      sharedAudioContext = new AudioCtx();
      audioGainNodes = {};
      audioActiveSources = {};
      audioNextTime = {};
   }
   if (sharedAudioContext.state === 'suspended') {
      sharedAudioContext.resume().catch(function () {});
   }
   if (name && !audioGainNodes[name]) {
      let gain = sharedAudioContext.createGain();
      gain.gain.value = 1.0;
      gain.connect(sharedAudioContext.destination);
      audioGainNodes[name] = gain;
      audioActiveSources[name] = [];
      audioNextTime[name] = 0;
   }
   return sharedAudioContext;
}

function toggleAudio(name) {
   if (monitorAudioEnabled[name]) {
      monitorAudioEnabled[name] = false;
      stopAudio(name);
      updateAudioButtonUI(name);
   } else {
      monitorAudioEnabled[name] = true;
      audioReconnectDelay[name] = 1500;
      ensureAudioContext(name);
      updateAudioButtonUI(name);
      if (!monitorPaused[name]) {
         createAudioWebSocket(name);
      }
   }
}

function toggleFullscreen(name) {
   let card = document.getElementById(`card-${name}`);
   if (!card) return;

   if (!document.fullscreenElement) {
      if (card.requestFullscreen) {
         card.requestFullscreen();
      } else if (card.webkitRequestFullscreen) {
         card.webkitRequestFullscreen();
      }
   } else {
      if (document.exitFullscreen) {
         document.exitFullscreen();
      } else if (document.webkitExitFullscreen) {
         document.webkitExitFullscreen();
      }
   }
}

// Track native fullscreen change to update icon
document.addEventListener('fullscreenchange', function () {
   $('.btn-fullscreen use').attr('href', document.fullscreenElement ? '#icon-compress' : '#icon-fullscreen');
});

// WebSocket Streaming
function createWebSocket(monitorName) {
   if (monitorPaused[monitorName]) return null;

   if (webSockets[monitorName] && webSockets[monitorName].readyState === WebSocket.OPEN) {
      return webSockets[monitorName];
   }

   let settings = getStreamSettings(monitorName);
   let jwt = Cookies.get("token") || "";
   let wsPre = ('https:' === document.location.protocol ? 'wss' : 'ws');
   let url = `${wsPre}://${hostname}/live/${monitorName}?quality=${settings.quality}&width=${settings.width}&token=${jwt}`;

   let ws = new WebSocket(url);
   webSockets[monitorName] = ws;

   ws.onopen = function () {
      requestAnimationFrame(function () {
         let monImg = $(`#${monitorName}`);
         if (!monImg.attr('src')) {
            $(`#${monitorName}-spinner`).removeClass('d-none');
            monImg.addClass('d-none');
         }
      });
   };

   ws.onmessage = function (evt) {
      if (monitorPaused[monitorName]) return;
      let blobData = evt.data;
      blobbase64tostring(blobData, function (b64) {
         let binData = base64stringtobinaryuint8array(b64);
         let decoded = pako.inflate(binData);
         let decodedBlob = new Blob([decoded]);
         blobbase64tostring(decodedBlob, function (b64Decoded) {
            let srcValue = `data:image/jpg;base64,${b64Decoded}`;
            requestAnimationFrame(function () {
               let monImg = $(`#${monitorName}`);
               let monSpinner = $(`#${monitorName}-spinner`);
               monSpinner.addClass('d-none');
               monImg.removeClass('d-none');
               monImg.attr('src', srcValue);
            });
         });
      });
   };

   ws.onclose = function () {
      delete webSockets[monitorName];
      if (connected && !monitorPaused[monitorName]) {
         setTimeout(createWebSocket, 1500, monitorName);
      }
   };

   ws.onerror = function () {
      ws.close();
   };

   return ws;
}

// Live Audio WebSocket Streaming (Web Audio API, SCAF Int16LE PCM)
const SCAF_HEADER_BYTES = 20;

function createAudioWebSocket(monitorName) {
   if (!connected || monitorPaused[monitorName] || !monitorAudioEnabled[monitorName]) return null;

   if (audioWebSockets[monitorName] &&
      (audioWebSockets[monitorName].readyState === WebSocket.OPEN ||
       audioWebSockets[monitorName].readyState === WebSocket.CONNECTING)) {
      return audioWebSockets[monitorName];
   }

   let jwt = Cookies.get("token") || "";
   let wsPre = ('https:' === document.location.protocol ? 'wss' : 'ws');
   let url = `${wsPre}://${hostname}/live/${encodeURIComponent(monitorName)}/audio?token=${jwt}`;

   let ws = new WebSocket(url);
   ws.binaryType = 'arraybuffer';
   audioWebSockets[monitorName] = ws;
   let receivedAudio = false;

   ws.onmessage = function (evt) {
      if (!monitorAudioEnabled[monitorName] || monitorPaused[monitorName]) return;
      if (!(evt.data instanceof ArrayBuffer)) return;
      receivedAudio = true;
      audioReconnectDelay[monitorName] = 1500;
      playAudioFrame(monitorName, evt.data);
   };

   ws.onclose = function () {
      if (audioWebSockets[monitorName] === ws) {
         delete audioWebSockets[monitorName];
      }
      if (connected && monitorAudioEnabled[monitorName] && !monitorPaused[monitorName] && monitorHasAudio[monitorName]) {
         let delay = audioReconnectDelay[monitorName] || 1500;
         if (!receivedAudio) {
            audioReconnectDelay[monitorName] = Math.min(delay * 2, 15000);
         }
         setTimeout(createAudioWebSocket, delay, monitorName);
      }
   };

   ws.onerror = function () {
      try {
         ws.close();
      } catch (e) {}
   };

   return ws;
}

function playAudioFrame(monitorName, arrayBuffer) {
   if (arrayBuffer.byteLength <= SCAF_HEADER_BYTES) return;
   let view = new DataView(arrayBuffer);
   // Verify "SCAF" magic
   if (view.getUint8(0) !== 0x53 || view.getUint8(1) !== 0x43 ||
       view.getUint8(2) !== 0x41 || view.getUint8(3) !== 0x46) {
      return;
   }
   let sampleRate = view.getUint32(4, true);
   let channels = view.getUint16(8, true);
   let bitsPerSample = view.getUint16(10, true);
   if (bitsPerSample !== 16 || sampleRate <= 0 || channels < 1 || channels > 2) {
      return;
   }

   let pcmBytes = arrayBuffer.byteLength - SCAF_HEADER_BYTES;
   let frameSize = channels * 2;
   let numFrames = Math.floor(pcmBytes / frameSize);
   if (numFrames <= 0) return;

   let ctx = ensureAudioContext(monitorName);
   if (!ctx) return;
   let gain = audioGainNodes[monitorName];
   if (!gain) return;

   let now = ctx.currentTime;
   let nextTime = audioNextTime[monitorName] || 0;
   // Drop excess burst frames rather than scheduling on top of already-queued audio
   if (nextTime > now + 0.45) {
      return;
   }
   if (nextTime < now + 0.01) {
      nextTime = now + 0.06;
   }

   let samples = new Int16Array(arrayBuffer, SCAF_HEADER_BYTES, numFrames * channels);
   let audioBuffer;
   try {
      audioBuffer = ctx.createBuffer(channels, numFrames, sampleRate);
      for (let ch = 0; ch < channels; ch++) {
         let channelData = audioBuffer.getChannelData(ch);
         for (let i = 0; i < numFrames; i++) {
            channelData[i] = samples[i * channels + ch] / 32768.0;
         }
      }
   } catch (e) {
      // Fallback for older Safari builds that reject sample rates below 22050 Hz
      if (sampleRate < 22050) {
         try {
            let upRate = sampleRate * 2;
            let upFrames = numFrames * 2;
            audioBuffer = ctx.createBuffer(channels, upFrames, upRate);
            for (let ch = 0; ch < channels; ch++) {
               let channelData = audioBuffer.getChannelData(ch);
               for (let i = 0; i < numFrames; i++) {
                  let cur = samples[i * channels + ch] / 32768.0;
                  let nxt = (i + 1 < numFrames) ? (samples[(i + 1) * channels + ch] / 32768.0) : cur;
                  channelData[i * 2] = cur;
                  channelData[i * 2 + 1] = (cur + nxt) * 0.5;
               }
            }
         } catch (e2) {
            return;
         }
      } else {
         return;
      }
   }

   let source = ctx.createBufferSource();
   source.buffer = audioBuffer;
   source.connect(gain);

   let activeList = audioActiveSources[monitorName];
   if (!activeList) {
      activeList = [];
      audioActiveSources[monitorName] = activeList;
   }
   activeList.push(source);
   source.onended = function () {
      let list = audioActiveSources[monitorName];
      if (!list) return;
      let idx = list.indexOf(source);
      if (idx >= 0) {
         list.splice(idx, 1);
      }
   };

   source.start(nextTime);
   audioNextTime[monitorName] = nextTime + audioBuffer.duration;
}

function stopAudio(monitorName) {
   if (audioWebSockets[monitorName]) {
      try {
         audioWebSockets[monitorName].onclose = null;
         audioWebSockets[monitorName].onerror = null;
         audioWebSockets[monitorName].close();
      } catch (e) {}
      delete audioWebSockets[monitorName];
   }
   if (audioActiveSources[monitorName]) {
      let sources = audioActiveSources[monitorName];
      audioActiveSources[monitorName] = [];
      sources.forEach(function (src) {
         try {
            src.onended = null;
            src.stop();
            src.disconnect();
         } catch (e) {}
      });
      delete audioActiveSources[monitorName];
   }
   if (audioGainNodes[monitorName]) {
      try {
         audioGainNodes[monitorName].disconnect();
      } catch (e) {}
      delete audioGainNodes[monitorName];
   }
   delete audioNextTime[monitorName];
   delete audioReconnectDelay[monitorName];
}

function cleanupWebSockets() {
   Object.keys(webSockets).forEach(function (name) {
      if (webSockets[name]) {
         try {
            webSockets[name].onclose = null;
            webSockets[name].onerror = null;
            webSockets[name].close();
         } catch (e) {}
      }
   });
   webSockets = {};

   Object.keys(audioWebSockets).forEach(function (name) {
      stopAudio(name);
   });
   Object.keys(audioGainNodes).forEach(function (name) {
      stopAudio(name);
   });
   if (sharedAudioContext) {
      try {
         sharedAudioContext.close();
      } catch (e) {}
      sharedAudioContext = null;
   }
   audioWebSockets = {};
   audioGainNodes = {};
   audioActiveSources = {};
   audioNextTime = {};
   audioReconnectDelay = {};
}

// Stats & Metrics
function getMonitorInfo(monitorName) {
   if (!connected) return;
   $.ajax({
      type: "GET",
      url: `info/${monitorName}`,
      timeout: 3000,
      success: function (data) {
         if (data) {
            let inFps = data.ReaderInFps || 0;
            let outFps = data.ReaderOutFps || 0;
            let hasAudio = Boolean(data.HasAudio);

            let inBadge = $(`#${monitorName}-reader-fps`);
            let outBadge = $(`#${monitorName}-process-fps`);

            inBadge.text(`In: ${inFps} FPS`);
            outBadge.text(`Out: ${outFps} FPS`);

            inBadge.removeClass('fps-warn fps-idle');
            outBadge.removeClass('fps-warn fps-idle');

            if (inFps === 0) inBadge.addClass('fps-warn');
            if (outFps === 0) outBadge.addClass('fps-warn');

            monitorHasAudio[monitorName] = hasAudio;
            let audioBtn = $(`#${monitorName}-audio-btn`);
            if (hasAudio) {
               audioBtn.removeClass('d-none');
            } else {
               audioBtn.addClass('d-none');
               if (monitorAudioEnabled[monitorName]) {
                  monitorAudioEnabled[monitorName] = false;
                  stopAudio(monitorName);
                  updateAudioButtonUI(monitorName);
               }
            }
         }
      },
      complete: function () {
         if (connected && !monitorPaused[monitorName]) {
            setTimeout(getMonitorInfo, 2000, monitorName);
         }
      }
   });
}

function getMemory() {
   if (!connected) return;
   $.ajax({
      type: "GET",
      url: "memory",
      timeout: 3000,
      success: function (data) {
         if (data) {
            let memoryDiv = $('#memory');
            let appMB = data.RAMAppMB || 0;
            let sysMB = data.RAMSystemMB || 0;
            let percent = sysMB > 0 ? ((appMB / sysMB) * 100).toFixed(1) : 0;

            memoryDiv.text(`App: ${appMB} MB | Sys: ${(sysMB / 1024).toFixed(1)} GB (${percent}%)`);
         }
      },
      complete: function () {
         if (connected) {
            setTimeout(getMemory, 3000);
         }
      }
   });
}
