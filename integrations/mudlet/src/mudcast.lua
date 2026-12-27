-- MUDcast Universal Broadcaster for Mudlet (MCSP v0.2)
--
-- Pure-Lua, MUD-agnostic client broadcaster using Mudlet's postHTTP().
-- Works on any MUD and against any MCSP v0.2 hub (default: https://mudcast.org).
--
-- Security & Protocol Invariants:
--   * Zero credentials over Telnet: RFC 8628 device pairing + Bearer tokens strictly
--     over HTTPS Authorization headers to the hub.
--   * Honest capability reporting: verified_mud = false, privacy_mode = "heuristic",
--     delay_enforced = false, profiles = ["basic"].
--   * Privacy filtering runs locally before buffering or transmission.
--   * Panic immediately wipes the local unsent queue, enters blackout, and sends a
--     CodePanic ("p") frame to purge the hub's unpublished delay ring [t_pub, t_now].

mudcast = mudcast or {}

mudcast.version = "0.2.0"
mudcast.protocol = "mcsp/0.2"

-- User-configurable defaults (preserved across reloads)
if mudcast.hub_url == nil then mudcast.hub_url = "https://mudcast.org" end
if mudcast.delay_sec == nil then mudcast.delay_sec = 30 end
mudcast.privacy_mode = "heuristic" -- Client-side capture is always heuristic
if mudcast.mask == nil then mudcast.mask = "none" end
if mudcast.batch_interval_ms == nil then mudcast.batch_interval_ms = 250 end
if mudcast.allow_clips == nil then mudcast.allow_clips = true end
if mudcast.allow_vod == nil then mudcast.allow_vod = false end
if mudcast.include_party_chat == nil then mudcast.include_party_chat = false end
if mudcast.title == nil then mudcast.title = "" end

-- Heuristic privacy filter patterns (matched against lowercased plain line).
-- Users may extend these tables in their own Mudlet scripts.
mudcast.privacy_patterns = mudcast.privacy_patterns or {
  -- Private tells, whispers, pages, telepathy
  "tells you",
  "tell you",
  "^you tell ",
  "whispers to you",
  "whispers:",
  "^you whisper",
  "pages you",
  "^you page ",
  "telepathically",
  "mind%-link",
  "%(private%)",
  "%[private%]",
  "%(tell%)",
  "%[tell%]",
  -- Password, passphrase, email, and credential prompts
  "password:",
  "passphrase:",
  "enter your password",
  "enter password",
  "new password",
  "confirm password",
  "re%-enter password",
  "secret key",
  "auth token",
  "bearer ",
  "mc_ingest_",
  "email address:",
  "e%-mail:",
}

-- Party / group chat patterns (excluded by default per MCSP v0.2 section 4.6).
mudcast.party_chat_patterns = mudcast.party_chat_patterns or {
  "tells the group",
  "^you tell the group",
  "tells the party",
  "^you tell the party",
  "%(group%)",
  "%[group%]",
  "%(party%)",
  "%[party%]",
  "^%(gtell%)",
  "^%[gtell%]",
  "gsays",
}

local MAX_FRAME_BYTES = 32 * 1024
local MAX_QUEUE_FRAMES = 500
local MAX_BATCH_RETRIES = 3

-- Internal runtime state (preserved across hot reloads if already initialized)
mudcast._state = mudcast._state or {
  status = "stopped", -- "stopped" | "pairing" | "live"
  device_code = nil,
  user_code = nil,
  verify_url = nil,
  pair_expires_at = 0,
  pair_interval = 2,
  pair_timer_id = nil,
  access_token = nil,
  broadcaster = nil,
  stream_id = nil,
  session_id = nil,
  watch_url = nil,
  effective_delay_sec = 0,
  seq = 0,
  batch_seq = 0,
  last_frame_ms = 0,
  hello_acked = false,
  queue = {},
  in_flight = nil,
  flush_timer_id = nil,
  handlers = {},
  last_pair_url = nil,
  last_clip_url = nil,
  mud = "",
  mud_name = "",
  character = "",
  frames_sent = 0,
  lines_filtered = 0,
  pending_stop = false,
}

local state = mudcast._state

--------------------------------------------------------------------------------
-- Helpers: Console output, URL validation, time, encoding
--------------------------------------------------------------------------------

local function escCecho(s)
  return tostring(s or ""):gsub("<", ""):gsub(">", "")
end

local function info(msg)
  if type(cecho) == "function" then
    cecho("\n<ansi_white>[ MUDcast ] " .. escCecho(msg) .. "<reset>\n")
  end
end

local function warn(msg)
  if type(cecho) == "function" then
    cecho("\n<yellow>[ MUDcast ] " .. escCecho(msg) .. "<reset>\n")
  end
end

local function errMsg(msg)
  if type(cecho) == "function" then
    cecho("\n<red>[ MUDcast ] " .. escCecho(msg) .. "<reset>\n")
  end
end

local function nowMs()
  if type(getEpoch) == "function" then
    local ok, ep = pcall(getEpoch)
    if ok and type(ep) == "number" then
      return math.floor(ep * 1000)
    end
  end
  return os.time() * 1000
end

local function urlEncode(str)
  str = tostring(str or "")
  return (str:gsub("([^%w%-_%.~])", function(c)
    return string.format("%%%02X", string.byte(c))
  end))
end

local function trim(s)
  return tostring(s or ""):match("^%s*(.-)%s*$")
end

--- Validate a hub base URL (strictly http:// or https://, no whitespace/control chars).
function mudcast.validateHubUrl(raw)
  local u = trim(raw)
  if u == "" then
    return nil, "Hub URL cannot be empty."
  end
  if u:find("[%c%s]") then
    return nil, "Hub URL cannot contain spaces or control characters."
  end
  local scheme, rest = u:match("^(https?)://(.+)$")
  if not scheme or not rest or rest == "" or rest:sub(1, 1) == "/" then
    return nil, "Hub URL must start with https:// or http:// (e.g. https://mudcast.org)."
  end
  u = u:gsub("/+$", "")
  return u, nil
end

--- Check whether a URL returned by a hub is safe to pass to openUrl().
function mudcast.isSafeWebUrl(raw)
  local u = trim(raw)
  if u == "" or u:find("[%c%s]") then
    return false
  end
  local scheme, rest = u:match("^(https?)://(.+)$")
  return scheme ~= nil and rest ~= nil and rest ~= "" and rest:sub(1, 1) ~= "/"
end

local function jsonEncode(tbl)
  if type(yajl) == "table" and type(yajl.to_string) == "function" then
    return yajl.to_string(tbl)
  end
  error("MUDcast requires Mudlet's built-in yajl JSON library")
end

local function jsonDecode(raw)
  if type(raw) ~= "string" or raw == "" then
    return nil
  end
  if type(yajl) == "table" and type(yajl.to_value) == "function" then
    local ok, val = pcall(yajl.to_value, raw)
    if ok and type(val) == "table" then
      return val
    end
  end
  return nil
end

local function killTimerSafe(id)
  if id and type(killTimer) == "function" then
    pcall(killTimer, id)
  end
end

local function newSessionId()
  return string.format("mudlet-%d-%06d", os.time(), math.random(0, 999999))
end

local function resolveConnectionMeta()
  local host, port = "", nil
  if type(getConnectionInfo) == "function" then
    local ok, h, p = pcall(getConnectionInfo)
    if ok and type(h) == "string" and h ~= "" then
      host = h
      port = tonumber(p)
    end
  end

  local mud = host
  if host ~= "" and port and port > 0 then
    mud = host .. ":" .. tostring(port)
  end
  if mud == "" then
    mud = "unknown-mud"
  end

  local mudName = host ~= "" and host or "Unknown MUD"

  local charName = ""
  if type(gmcp) == "table" and type(gmcp.Char) == "table" then
    if type(gmcp.Char.Status) == "table" and type(gmcp.Char.Status.name) == "string" then
      charName = gmcp.Char.Status.name
    elseif type(gmcp.Char.Base) == "table" and type(gmcp.Char.Base.name) == "string" then
      charName = gmcp.Char.Base.name
    end
  end
  if charName == "" and type(getProfileName) == "function" then
    local ok, prof = pcall(getProfileName)
    if ok and type(prof) == "string" then
      charName = prof
    end
  end

  return mud, mudName, charName
end

--------------------------------------------------------------------------------
-- ANSI SGR Reconstruction & Control Sequence Sanitization
--------------------------------------------------------------------------------

--- Strip OSC (including OSC 52), DCS, APC, PM, and non-SGR CSI control sequences.
function mudcast.stripUnsafeEscapes(s)
  if type(s) ~= "string" or s == "" then
    return ""
  end
  -- OSC: ESC ] ... BEL or ESC \
  s = s:gsub("\27%].-\7", "")
  s = s:gsub("\27%].-\27\\", "")
  -- DCS / APC / PM / SOS: ESC [P_^X] ... ESC \
  s = s:gsub("\27[P_%^X].-\27\\", "")
  -- Non-SGR CSI: ESC [ params final (where final is not 'm')
  s = s:gsub("\27%[[0-9;:%?]*([%z\1-\108\110-\127])", "")
  return s
end

--- Convert Mudlet copy2decho() color markup (<r,g,b:r,g,b>, <r,g,b>, <:r,g,b>, <r>)
--- into standard 24-bit ANSI SGR escape sequences.
function mudcast.dechoToAnsi(dechoStr)
  if type(dechoStr) ~= "string" or dechoStr == "" then
    return ""
  end
  local usedColor = false
  local out = dechoStr:gsub("<([0-9,:r]+)>", function(tag)
    if tag == "r" then
      usedColor = true
      return "\27[0m"
    end
    local fg, bg = tag:match("^(%d+,%d+,%d+):(%d+,%d+,%d+)$")
    if fg and bg then
      local fr, fgC, fb = fg:match("^(%d+),(%d+),(%d+)$")
      local br, bgC, bb = bg:match("^(%d+),(%d+),(%d+)$")
      usedColor = true
      return string.format("\27[38;2;%s;%s;%s;48;2;%s;%s;%sm", fr, fgC, fb, br, bgC, bb)
    end
    local fr, fgC, fb = tag:match("^(%d+),(%d+),(%d+)$")
    if fr then
      usedColor = true
      return string.format("\27[38;2;%s;%s;%sm", fr, fgC, fb)
    end
    local br, bgC, bb = tag:match("^:(%d+),(%d+),(%d+)$")
    if br then
      usedColor = true
      return string.format("\27[48;2;%s;%s;%sm", br, bgC, bb)
    end
    return "<" .. tag .. ">"
  end)
  if usedColor then
    out = out .. "\27[0m"
  end
  return out
end

--- Heuristic privacy filter (explicitly declared as privacy_mode = "heuristic").
function mudcast.isPrivateLine(plainLine)
  if type(plainLine) ~= "string" or plainLine == "" then
    return false
  end
  local lower = plainLine:lower()
  for _, pat in ipairs(mudcast.privacy_patterns) do
    if lower:find(pat) then
      return true
    end
  end
  if not mudcast.include_party_chat then
    for _, pat in ipairs(mudcast.party_chat_patterns) do
      if lower:find(pat) then
        return true
      end
    end
  end
  return false
end

--- Capture the current Mudlet line with ANSI SGR colors preserved when possible.
function mudcast.captureCurrentLine()
  local plain = ""
  if type(getCurrentLine) == "function" then
    local ok, line = pcall(getCurrentLine)
    if ok and type(line) == "string" then
      plain = line
    end
  end

  local ansi = plain
  if type(selectCurrentLine) == "function" and type(copy2decho) == "function" then
    local ok, dechoLine = pcall(function()
      selectCurrentLine()
      local d = copy2decho()
      if type(deselect) == "function" then
        deselect()
      end
      return d
    end)
    if ok and type(dechoLine) == "string" and dechoLine ~= "" then
      ansi = mudcast.dechoToAnsi(dechoLine)
    end
  end

  ansi = mudcast.stripUnsafeEscapes(ansi)
  return plain, ansi
end

--------------------------------------------------------------------------------
-- Frame Queueing & Batch Ingest (/v1/ingest/batch)
--------------------------------------------------------------------------------

local function buildHello()
  local cols, rows = 80, 28
  if type(getWindowWrap) == "function" then
    local ok, w = pcall(getWindowWrap, "main")
    if ok and type(w) == "number" and w >= 20 and w <= 400 then
      cols = math.floor(w)
    end
  end

  return {
    type = "hello",
    protocol = mudcast.protocol,
    meta = {
      stream_id = state.stream_id,
      session_id = state.session_id,
      title = mudcast.title ~= "" and mudcast.title or (state.mud_name .. " (Mudlet)"),
      mud = state.mud,
      mud_name = state.mud_name,
      broadcaster = state.broadcaster or "",
      broadcaster_type = "human",
      character = state.character,
      capabilities = {
        verified_mud = false,
        privacy_mode = "heuristic",
        delay_enforced = false,
        profiles = { "basic" },
      },
      retention = {
        allow_clips = mudcast.allow_clips == true,
        allow_vod = mudcast.allow_vod == true,
      },
      term = {
        cols = cols,
        rows = rows,
        source_encoding = "utf-8",
      },
      delay_sec = math.max(0, math.floor(tonumber(mudcast.delay_sec) or 30)),
    },
  }
end

function mudcast._enqueueFrame(code, data)
  if state.status ~= "live" then
    return false
  end

  local t = nowMs()
  local dt = 0
  if state.last_frame_ms > 0 then
    dt = t - state.last_frame_ms
    if dt < 0 then dt = 0 end
  end
  state.last_frame_ms = t
  state.seq = state.seq + 1

  -- Enforce 32 KB frame payload cap for output strings
  if code == "o" and type(data) == "string" and #data > MAX_FRAME_BYTES - 64 then
    data = data:sub(1, MAX_FRAME_BYTES - 64) .. "\27[0m\r\n"
  end

  if #state.queue >= MAX_QUEUE_FRAMES then
    table.remove(state.queue, 1)
  end

  state.queue[#state.queue + 1] = {
    seq = state.seq,
    dt_ms = dt,
    code = code,
    data = data,
  }
  return true
end

local function scheduleFlushTimer()
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil
  if state.status ~= "live" then
    return
  end
  local sec = math.max(0.05, (tonumber(mudcast.batch_interval_ms) or 250) / 1000)
  if type(tempTimer) == "function" then
    state.flush_timer_id = tempTimer(sec, function()
      state.flush_timer_id = nil
      mudcast.flush(false)
      if state.status == "live" then
        scheduleFlushTimer()
      end
    end)
  end
end

local function postBatchPayload(batchObj)
  local url = mudcast.hub_url .. "/v1/ingest/batch"
  local headers = {
    ["Content-Type"] = "application/json",
  }
  if state.access_token and state.access_token ~= "" then
    headers["Authorization"] = "Bearer " .. state.access_token
  end
  local body = jsonEncode(batchObj)
  postHTTP(body, url, headers)
end

function mudcast.flush(immediate)
  if state.status ~= "live" and not state.pending_stop then
    return
  end
  if state.in_flight ~= nil and not immediate then
    return
  end
  if #state.queue == 0 and state.hello_acked then
    return
  end

  local frames = state.queue
  state.queue = {}

  -- Ensure frames is always a non-empty JSON array when serializing with yajl.
  local includeHello = not state.hello_acked
  state.batch_seq = state.batch_seq + 1
  local batchId = string.format("%s-%d", state.session_id, state.batch_seq)

  local req = {
    batch_id = batchId,
    stream_id = state.stream_id,
    session_id = state.session_id,
  }
  if includeHello then
    req.hello = buildHello()
  end
  if #frames > 0 then
    req.frames = frames
  end

  state.in_flight = {
    batch_id = batchId,
    req = req,
    frame_count = #frames,
    retries = 0,
  }

  postBatchPayload(req)
end

--------------------------------------------------------------------------------
-- Capture Hooks: Lines & GMCP
--------------------------------------------------------------------------------

--- Called by the catch-all Mudlet trigger on every incoming line.
function mudcast.onLine()
  if state.status ~= "live" then
    return
  end
  if mudcast.mask == "blackout" then
    return
  end

  local plain, ansi = mudcast.captureCurrentLine()
  if mudcast.isPrivateLine(plain) then
    state.lines_filtered = state.lines_filtered + 1
    return
  end

  mudcast._enqueueFrame("o", ansi .. "\r\n")
end

--- Called by anonymous GMCP event handlers for standard packages.
function mudcast._onGmcp(pkg)
  if state.status ~= "live" then
    return
  end
  if mudcast.mask == "blackout" then
    return
  end
  if mudcast.mask == "map" and (pkg == "Room.Info" or pkg:sub(1, 5) == "Room.") then
    return
  end
  if type(gmcp) ~= "table" then
    return
  end

  local section, sub = pkg:match("^([^%.]+)%.(.+)$")
  if not section or not sub then
    return
  end
  local secTbl = gmcp[section]
  if type(secTbl) ~= "table" then
    return
  end
  local payload = secTbl[sub]
  if payload == nil then
    return
  end

  mudcast._enqueueFrame("g", {
    pkg = pkg,
    data = payload,
  })
end

--------------------------------------------------------------------------------
-- RFC 8628 Device Pairing Flow
--------------------------------------------------------------------------------

local function clearPairingState()
  killTimerSafe(state.pair_timer_id)
  state.pair_timer_id = nil
  state.device_code = nil
  state.user_code = nil
  state.verify_url = nil
  state.pair_expires_at = 0
  state.pair_interval = 2
end

local function resetSessionState()
  clearPairingState()
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil
  state.status = "stopped"
  state.access_token = nil
  state.broadcaster = nil
  state.stream_id = nil
  state.session_id = nil
  state.watch_url = nil
  state.effective_delay_sec = 0
  state.seq = 0
  state.batch_seq = 0
  state.last_frame_ms = 0
  state.hello_acked = false
  state.queue = {}
  state.in_flight = nil
  state.frames_sent = 0
  state.lines_filtered = 0
  state.pending_stop = false
  mudcast.mask = "none"
end

function mudcast._pollDeviceToken()
  state.pair_timer_id = nil
  if state.status ~= "pairing" or not state.device_code then
    return
  end
  if os.time() >= state.pair_expires_at then
    clearPairingState()
    state.status = "stopped"
    warn("Pairing code expired. Run 'mc live' to try again.")
    return
  end

  local url = mudcast.hub_url .. "/v1/device/token"
  local body = jsonEncode({ device_code = state.device_code })
  postHTTP(body, url, { ["Content-Type"] = "application/json" })
end

local function scheduleNextPoll()
  if state.status ~= "pairing" then
    return
  end
  killTimerSafe(state.pair_timer_id)
  local delay = math.max(1, tonumber(state.pair_interval) or 2)
  if type(tempTimer) == "function" then
    state.pair_timer_id = tempTimer(delay, mudcast._pollDeviceToken)
  end
end

local function startBroadcastSession(tokenResp)
  clearPairingState()
  state.status = "live"
  state.access_token = tokenResp.access_token
  state.broadcaster = tokenResp.broadcaster or ""
  state.stream_id = tokenResp.stream_id
  state.session_id = newSessionId()
  state.effective_delay_sec = math.max(0, math.floor(tonumber(mudcast.delay_sec) or 30))
  state.seq = 0
  state.batch_seq = 0
  state.last_frame_ms = nowMs()
  state.hello_acked = false
  state.queue = {}
  state.in_flight = nil
  state.frames_sent = 0
  state.lines_filtered = 0
  state.pending_stop = false
  mudcast.mask = "none"

  state.watch_url = mudcast.hub_url .. "/?stream=" .. urlEncode(state.stream_id)

  info(string.format(
    "LIVE as %s (%ds delay, heuristic privacy filter)",
    state.broadcaster ~= "" and state.broadcaster or state.stream_id,
    state.effective_delay_sec
  ))
  if mudcast.isSafeWebUrl(state.watch_url) and type(cechoLink) == "function" then
    state.last_pair_url = state.watch_url
    cecho("<ansi_white>[ MUDcast ] Watch: <reset>")
    cechoLink("<cyan>" .. escCecho(state.watch_url) .. "<reset>\n", "openUrl(mudcast._state.last_pair_url)", "Open live stream in browser", true)
  else
    info("Watch URL: " .. state.watch_url)
  end

  -- Emit initial status frame so the first batch always carries a valid non-empty frames array
  mudcast._enqueueFrame("s", {
    mask = mudcast.mask,
    delay_sec = state.effective_delay_sec,
    state = "live",
  })
  mudcast.flush(true)
  scheduleFlushTimer()
end

--------------------------------------------------------------------------------
-- HTTP Response Handlers (sysPostHttpDone / sysPostHttpError)
--------------------------------------------------------------------------------

local function isHubEndpoint(url, suffix)
  if type(url) ~= "string" then
    return false
  end
  local expected = mudcast.hub_url .. suffix
  return url == expected
end

function mudcast._onHttpDone(_, responseBody, url)
  if type(url) ~= "string" then
    return
  end

  -- 1. POST /v1/device/code
  if isHubEndpoint(url, "/v1/device/code") then
    if state.status ~= "pairing" then
      return
    end
    local resp = jsonDecode(responseBody)
    if not resp or not resp.device_code or not resp.user_code then
      clearPairingState()
      state.status = "stopped"
      errMsg("Unexpected pairing response from hub.")
      return
    end

    state.device_code = resp.device_code
    state.user_code = resp.user_code
    state.verify_url = resp.verification_uri_complete or resp.verification_uri or (mudcast.hub_url .. "/pair")
    state.pair_interval = math.max(1, tonumber(resp.interval) or 2)
    state.pair_expires_at = os.time() + math.max(30, tonumber(resp.expires_in) or 300)

    cecho(string.format(
      "\n<ansi_white>[ MUDcast ] Pairing code: <yellow>%s<ansi_white> (expires in %ds)<reset>\n",
      escCecho(state.user_code),
      math.floor(tonumber(resp.expires_in) or 300)
    ))
    if mudcast.isSafeWebUrl(state.verify_url) and type(cechoLink) == "function" then
      state.last_pair_url = state.verify_url
      cecho("<ansi_white>[ MUDcast ] Approve in browser: <reset>")
      cechoLink("<cyan>" .. escCecho(state.verify_url) .. "<reset>\n", "openUrl(mudcast._state.last_pair_url)", "Open MUDcast pairing page", true)
    else
      info("Visit " .. tostring(state.verify_url) .. " and enter " .. tostring(state.user_code))
    end

    scheduleNextPoll()
    return
  end

  -- 2. POST /v1/device/token
  if isHubEndpoint(url, "/v1/device/token") then
    if state.status ~= "pairing" then
      return
    end
    local resp = jsonDecode(responseBody)
    if resp and resp.access_token and resp.stream_id then
      startBroadcastSession(resp)
      return
    end
    if resp and resp.error == "authorization_pending" then
      scheduleNextPoll()
      return
    end
    if resp and resp.error == "slow_down" then
      state.pair_interval = (tonumber(state.pair_interval) or 2) + 2
      scheduleNextPoll()
      return
    end
    clearPairingState()
    state.status = "stopped"
    errMsg("Pairing failed: " .. tostring(resp and (resp.error_description or resp.error) or "invalid token response"))
    return
  end

  -- 3. POST /v1/ingest/batch
  if isHubEndpoint(url, "/v1/ingest/batch") then
    local resp = jsonDecode(responseBody)
    local inflight = state.in_flight
    state.in_flight = nil
    state.hello_acked = true
    if inflight then
      state.frames_sent = state.frames_sent + (inflight.frame_count or 0)
    end
    if resp and type(resp.effective_delay_sec) == "number" then
      state.effective_delay_sec = resp.effective_delay_sec
    end
    if state.pending_stop then
      resetSessionState()
      info("Stream stopped.")
    end
    return
  end

  -- 4. POST /v1/streams/<id>/clips
  if state.stream_id and isHubEndpoint(url, "/v1/streams/" .. urlEncode(state.stream_id) .. "/clips") then
    local resp = jsonDecode(responseBody)
    if resp and resp.clip_url then
      local fullUrl = resp.clip_url
      if fullUrl:sub(1, 1) == "/" then
        fullUrl = mudcast.hub_url .. fullUrl
      end
      if mudcast.isSafeWebUrl(fullUrl) and type(cechoLink) == "function" then
        state.last_clip_url = fullUrl
        cecho("\n<ansi_white>[ MUDcast ] Clip saved: <reset>")
        cechoLink("<cyan>" .. escCecho(fullUrl) .. "<reset>\n", "openUrl(mudcast._state.last_clip_url)", "Open clip in browser", true)
      else
        info("Clip saved: " .. fullUrl)
      end
    else
      info("Clip marker recorded.")
    end
    return
  end
end

function mudcast._onHttpError(_, errorText, url, responseBody)
  if type(url) ~= "string" then
    return
  end

  -- 1. POST /v1/device/code
  if isHubEndpoint(url, "/v1/device/code") then
    if state.status ~= "pairing" then
      return
    end
    clearPairingState()
    state.status = "stopped"
    errMsg("Failed to request pairing code from " .. mudcast.hub_url .. ": " .. tostring(errorText))
    return
  end

  -- 2. POST /v1/device/token (HTTP 400 is normal for RFC 8628 authorization_pending!)
  if isHubEndpoint(url, "/v1/device/token") then
    if state.status ~= "pairing" then
      return
    end
    local parsed = jsonDecode(responseBody) or jsonDecode(errorText)
    if parsed and parsed.error then
      if parsed.error == "authorization_pending" then
        scheduleNextPoll()
        return
      elseif parsed.error == "slow_down" then
        state.pair_interval = (tonumber(state.pair_interval) or 2) + 2
        scheduleNextPoll()
        return
      else
        clearPairingState()
        state.status = "stopped"
        errMsg("Pairing ended (" .. tostring(parsed.error) .. "): " .. tostring(parsed.error_description or ""))
        return
      end
    end

    -- Fallback for older Mudlet builds (<4.16) that omit responseBody on 400 errors:
    -- Keep polling on HTTP 400 / Bad Request until the pairing code expires.
    local errLower = tostring(errorText or ""):lower()
    if os.time() < state.pair_expires_at and (errLower:find("400") or errLower:find("bad request")) then
      scheduleNextPoll()
      return
    end

    clearPairingState()
    state.status = "stopped"
    errMsg("Pairing poll failed: " .. tostring(errorText))
    return
  end

  -- 3. POST /v1/ingest/batch
  if isHubEndpoint(url, "/v1/ingest/batch") then
    local errLower = tostring(errorText or ""):lower()
    if errLower:find("401") or errLower:find("unauthorized") then
      resetSessionState()
      errMsg("Ingest token rejected (401 Unauthorized). Stream stopped; run 'mc live' to re-pair.")
      return
    end

    local inflight = state.in_flight
    state.in_flight = nil
    if state.pending_stop then
      resetSessionState()
      warn("Stream stopped (final batch failed: " .. tostring(errorText) .. ").")
      return
    end

    if inflight and inflight.retries < MAX_BATCH_RETRIES then
      inflight.retries = inflight.retries + 1
      state.in_flight = inflight
      if type(tempTimer) == "function" then
        tempTimer(0.5 * inflight.retries, function()
          if state.status == "live" and state.in_flight == inflight then
            postBatchPayload(inflight.req)
          end
        end)
      end
      return
    end

    warn("Batch delivery failed after retries: " .. tostring(errorText))
    return
  end

  -- 4. POST /v1/streams/<id>/clips
  if state.stream_id and isHubEndpoint(url, "/v1/streams/" .. urlEncode(state.stream_id) .. "/clips") then
    warn("Clip marker sent, but hub clip export returned an error: " .. tostring(errorText))
    return
  end
end

--------------------------------------------------------------------------------
-- Public Commands
--------------------------------------------------------------------------------

function mudcast.live(delayArg)
  if state.status == "live" then
    info("Already live: " .. tostring(state.watch_url))
    return
  end
  if state.status == "pairing" then
    warn("Pairing already in progress (code " .. tostring(state.user_code or "...") .. "). Type 'mc stop' to cancel.")
    return
  end

  if delayArg and trim(delayArg) ~= "" then
    local d = tonumber(trim(delayArg))
    if not d or d < 0 then
      errMsg("Delay must be a non-negative number of seconds (e.g. 'mc live 30').")
      return
    end
    mudcast.delay_sec = math.floor(d)
  end

  local validHub, hubErr = mudcast.validateHubUrl(mudcast.hub_url)
  if not validHub then
    errMsg(hubErr)
    return
  end
  mudcast.hub_url = validHub

  local mud, mudName, charName = resolveConnectionMeta()
  state.mud = mud
  state.mud_name = mudName
  state.character = charName
  state.status = "pairing"

  info(string.format("Requesting pairing code from %s (delay: %ds, heuristic filter)...", mudcast.hub_url, mudcast.delay_sec))

  local reqBody = jsonEncode({
    mud = state.mud,
    mud_name = state.mud_name,
    character = state.character,
    title = mudcast.title,
    broadcaster_type = "human",
    client = "mudlet",
  })
  postHTTP(reqBody, mudcast.hub_url .. "/v1/device/code", {
    ["Content-Type"] = "application/json",
  })
end

function mudcast.stop()
  if state.status == "pairing" then
    resetSessionState()
    info("Pairing cancelled.")
    return
  end
  if state.status ~= "live" then
    info("Not currently broadcasting.")
    return
  end

  state.pending_stop = true
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil

  mudcast._enqueueFrame("x", { reason = "stopped" })
  mudcast.flush(true)

  -- Safety fallback in case the HTTP ack never arrives
  if type(tempTimer) == "function" then
    tempTimer(3, function()
      if state.pending_stop then
        resetSessionState()
        info("Stream stopped.")
      end
    end)
  end
end

function mudcast.toggleMask()
  if state.status ~= "live" then
    warn("Not currently live. Start with 'mc live'.")
    return
  end
  if mudcast.mask == "map" then
    mudcast.mask = "none"
  else
    mudcast.mask = "map"
  end
  mudcast._enqueueFrame("s", {
    mask = mudcast.mask,
    delay_sec = state.effective_delay_sec,
  })
  mudcast.flush(true)
  if mudcast.mask == "map" then
    info("Map mask ON (Room.Info suppressed).")
  else
    info("Mask OFF (normal streaming resumed).")
  end
end

function mudcast.toggleBlackout()
  if state.status ~= "live" then
    warn("Not currently live. Start with 'mc live'.")
    return
  end
  if mudcast.mask == "blackout" then
    mudcast.mask = "none"
  else
    mudcast.mask = "blackout"
  end
  mudcast._enqueueFrame("s", {
    mask = mudcast.mask,
    delay_sec = state.effective_delay_sec,
  })
  mudcast.flush(true)
  if mudcast.mask == "blackout" then
    warn("BLACKOUT ON (all output, GMCP, and markers suppressed).")
  else
    info("Blackout OFF (normal streaming resumed).")
  end
end

function mudcast.panic()
  if state.status ~= "live" then
    warn("Not currently live.")
    return
  end
  -- Immediately wipe all local unsent frames and enter blackout before sending CodePanic ("p")
  state.queue = {}
  mudcast.mask = "blackout"
  mudcast._enqueueFrame("p", { reason = "user_panic" })
  mudcast.flush(true)
  warn("PANIC SENT — local queue wiped, hub delay ring purged, and blackout active. Run 'mc blackout' when safe to resume.")
end

function mudcast.clip(titleArg)
  if state.status ~= "live" then
    warn("Not currently live. Start with 'mc live'.")
    return
  end
  if mudcast.mask == "blackout" then
    warn("Cannot create clip while blackout is active.")
    return
  end

  local title = trim(titleArg)
  local label = title ~= "" and title or "Clip"

  mudcast._enqueueFrame("m", {
    label = label,
    kind = "clip",
  })
  mudcast.flush(true)

  local url = mudcast.hub_url .. "/v1/streams/" .. urlEncode(state.stream_id) .. "/clips"
  local headers = {
    ["Content-Type"] = "application/json",
  }
  if state.access_token and state.access_token ~= "" then
    headers["Authorization"] = "Bearer " .. state.access_token
  end
  postHTTP(jsonEncode({ title = title }), url, headers)
  info("Clip requested" .. (title ~= "" and (": " .. title) or "."))
end

function mudcast.setHub(urlArg)
  if state.status ~= "stopped" then
    warn("Stop your current stream ('mc stop') before changing the hub URL.")
    return
  end
  local valid, err = mudcast.validateHubUrl(urlArg)
  if not valid then
    errMsg(err)
    return
  end
  mudcast.hub_url = valid
  info("Hub URL set to: " .. mudcast.hub_url)
end

function mudcast.setDelay(secArg)
  local d = tonumber(trim(secArg))
  if not d or d < 0 then
    errMsg("Usage: mc delay <seconds> (e.g. 'mc delay 60').")
    return
  end
  mudcast.delay_sec = math.floor(d)
  if state.status == "live" then
    state.effective_delay_sec = mudcast.delay_sec
    mudcast._enqueueFrame("s", {
      mask = mudcast.mask,
      delay_sec = mudcast.delay_sec,
    })
    mudcast.flush(true)
  end
  info(string.format("Stream delay set to %ds.", mudcast.delay_sec))
end

function mudcast.status()
  local lines = {
    "Status: " .. tostring(state.status),
    "Hub: " .. tostring(mudcast.hub_url),
    "Privacy: heuristic (client-side filter; " .. tostring(state.lines_filtered) .. " lines filtered this session)",
    "Delay: " .. tostring(mudcast.delay_sec) .. "s" ..
      (state.status == "live" and (" (hub effective: " .. tostring(state.effective_delay_sec) .. "s)") or ""),
    "Mask: " .. tostring(mudcast.mask),
  }
  if state.status == "live" then
    lines[#lines + 1] = "Stream ID: " .. tostring(state.stream_id)
    lines[#lines + 1] = "Watch URL: " .. tostring(state.watch_url)
    lines[#lines + 1] = string.format("Frames sent: %d (queued: %d)", state.frames_sent, #state.queue)
  elseif state.status == "pairing" then
    lines[#lines + 1] = "Pairing code: " .. tostring(state.user_code or "pending")
  end
  cecho("\n<ansi_white>[ MUDcast ] " .. escCecho(table.concat(lines, "\n[ MUDcast ] ")) .. "<reset>\n")
end

function mudcast.help()
  cecho([[
<ansi_white>
[ MUDcast v]] .. escCecho(mudcast.version) .. [[ — Universal Pure-Lua Broadcaster ]
  mc live [delay]   Pair via browser (RFC 8628) and start broadcasting
  mc stop           Stop broadcasting cleanly
  mc mask           Toggle map mask (hides Room.Info)
  mc blackout       Toggle full blackout (hides all output & GMCP)
  mc panic          Purge unpublished delay buffer & enter blackout
  mc clip [title]   Mark & save a clip from the live stream
  mc delay <sec>    Set stream delay in seconds (default: 30)
  mc hub <url>      Set custom/self-hosted hub URL (default: https://mudcast.org)
  mc status         Show stream, delay, mask, and filter status
  mc help           Show this help
  (All commands also accept 'mudcast <cmd>'.)
<reset>
]])
end

function mudcast.command(rawArgs)
  local input = trim(rawArgs)
  if input == "" then
    mudcast.help()
    return
  end
  local cmd, rest = input:match("^(%S+)%s*(.*)$")
  cmd = (cmd or ""):lower()
  rest = trim(rest)

  if cmd == "live" or cmd == "start" then
    mudcast.live(rest)
  elseif cmd == "stop" then
    mudcast.stop()
  elseif cmd == "mask" then
    mudcast.toggleMask()
  elseif cmd == "blackout" then
    mudcast.toggleBlackout()
  elseif cmd == "panic" then
    mudcast.panic()
  elseif cmd == "clip" then
    mudcast.clip(rest)
  elseif cmd == "hub" then
    mudcast.setHub(rest)
  elseif cmd == "delay" then
    mudcast.setDelay(rest)
  elseif cmd == "status" then
    mudcast.status()
  elseif cmd == "help" then
    mudcast.help()
  else
    warn("Unknown command '" .. cmd .. "'. Type 'mc help' for available commands.")
  end
end

--------------------------------------------------------------------------------
-- Event Registration & Cleanup
--------------------------------------------------------------------------------

function mudcast._on(key, event, fn)
  if type(registerAnonymousEventHandler) ~= "function" then
    return
  end
  if state.handlers[key] and type(killAnonymousEventHandler) == "function" then
    pcall(killAnonymousEventHandler, state.handlers[key])
  end
  state.handlers[key] = registerAnonymousEventHandler(event, fn)
end

function mudcast._offAll()
  if type(killAnonymousEventHandler) == "function" then
    for key, id in pairs(state.handlers) do
      pcall(killAnonymousEventHandler, id)
      state.handlers[key] = nil
    end
  end
  killTimerSafe(state.pair_timer_id)
  killTimerSafe(state.flush_timer_id)
  state.pair_timer_id = nil
  state.flush_timer_id = nil
end

mudcast._on("http_done", "sysPostHttpDone", mudcast._onHttpDone)
mudcast._on("http_error", "sysPostHttpError", mudcast._onHttpError)
mudcast._on("gmcp_vitals", "gmcp.Char.Vitals", function() mudcast._onGmcp("Char.Vitals") end)
mudcast._on("gmcp_status", "gmcp.Char.Status", function() mudcast._onGmcp("Char.Status") end)
mudcast._on("gmcp_room", "gmcp.Room.Info", function() mudcast._onGmcp("Room.Info") end)
mudcast._on("disconnect", "sysDisconnectionEvent", function()
  if state.status == "live" then
    mudcast.stop()
  elseif state.status == "pairing" then
    resetSessionState()
  end
end)
mudcast._on("uninstall", "sysUninstallPackage", function(_, name)
  if name == "mudcast" then
    if state.status == "live" then
      mudcast.stop()
    end
    mudcast._offAll()
  end
end)

if not mudcast._loaded_banner_shown then
  mudcast._loaded_banner_shown = true
  info("Loaded MUDcast v" .. mudcast.version .. " (universal pure-Lua). Type 'mc help' to get started.")
end
