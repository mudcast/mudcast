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
--   * Nothing is sent until the player reviews a preview and types 'mc confirm'.
--     GMCP, character name, clips, and VOD are all off by default.
--   * Panic immediately stops local capture and sends a CodePanic ("p") frame. The
--     purge is reported only after the hub acknowledges that exact batch.

mudcast = mudcast or {}

mudcast.version = "0.3.0"
mudcast.protocol = "mcsp/0.2"

-- User-configurable defaults (preserved across reloads)
if mudcast.hub_url == nil then mudcast.hub_url = "https://mudcast.org" end
if mudcast.delay_sec == nil then mudcast.delay_sec = 30 end
mudcast.privacy_mode = "heuristic" -- Client-side capture is always heuristic
if mudcast.mask == nil then mudcast.mask = "none" end
if mudcast.batch_interval_ms == nil then mudcast.batch_interval_ms = 250 end
if mudcast.allow_clips == nil then mudcast.allow_clips = false end
if mudcast.allow_vod == nil then mudcast.allow_vod = false end
if mudcast.share_gmcp == nil then mudcast.share_gmcp = false end
if mudcast.character == nil then mudcast.character = "" end -- public name, never auto-filled
if mudcast.include_party_chat == nil then mudcast.include_party_chat = false end
if mudcast.title == nil then mudcast.title = "" end

-- Heuristic privacy filter patterns (matched against lowercased plain line).
-- Users may extend these tables in their own Mudlet scripts.
local DEFAULT_PRIVACY_PATTERNS = {
  -- Private tells, whispers, pages, telepathy
  "tells you",
  "tells your ",
  "tell you",
  "tell from",
  "sends you a tell",
  "send you a tell",
  "receive a tell",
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
  "password%s*%?",
  "password%s*>",
  "type your password",
  "passphrase",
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
  "email%s*[:%?]%s*$",
  "e%-mail%s*[:%?]%s*$",
  "passcode",
  "%f[%a]pin%s*[:%?]%s*$",
  "whispers",
  "you reply",
  "replies to you",
  -- Outgoing private forms + non-English tell/whisper forms (mirrors cmd/mudcast heuristic)
  "you whisper",
  "you message",
  "you send ",
  "du sagst",
  "sagt dir",
  "flüstert dir",
  "te dice",
  "te dit",
  "ti dice",
  "le dices",
  "le dici",
  "chuchote",
  "susurra",
  "sussurra",
}

-- Party / group chat patterns (excluded by default per MCSP v0.2 section 4.6).
local DEFAULT_PARTY_PATTERNS = {
  "tells the group",
  "^you tell the group",
  "tells the party",
  "^you tell the party",
  "tell the group",
  "tell the party",
  "says to the group",
  "says to the party",
  "group says",
  "party says",
  "^group:",
  "^party:",
  "%(group%)",
  "%[group%]",
  "%(party%)",
  "%[party%]",
  "^%(gtell%)",
  "^%[gtell%]",
  "gsays",
  "tells the clan",
  "tells the guild",
  "%[clan%]",
  "%[guild%]",
  "%(clan%)",
  "%(guild%)",
  "%[raid%]",
  "%(raid%)",
  "clan says",
  "guild says",
  "raid says",
  "gtell",
  "says? to the raid",
  "say to the group",
  "say to the party",
  "tells the raid",
  "^clan:",
  "^guild:",
  "^raid:",
  "party:", "group:", "party—", "group—",
  "%[fellowship%]", "%(fellowship%)", "^fellowship:", "fellowship—",
  "%[cohort%]", "%(cohort%)", "^cohort:", "cohort—",
  "%[alliance%]", "%(alliance%)", "^alliance:", "alliance—",
  "%[company%]", "%(company%)", "^company:", "company—",
  "%[squad%]", "%(squad%)", "^squad:", "squad—",
  "%[team%]", "%(team%)", "^team:", "team—",
}

-- An upgrade in a running profile keeps the old table, so add missing defaults.
local function withDefaults(list, defaults)
  local seen = {}
  for _, p in ipairs(list) do seen[p] = true end
  for _, p in ipairs(defaults) do
    if not seen[p] then list[#list + 1] = p end
  end
  return list
end
mudcast.party_chat_patterns = withDefaults(mudcast.party_chat_patterns or {}, DEFAULT_PARTY_PATTERNS)
mudcast.privacy_patterns = withDefaults(mudcast.privacy_patterns or {}, DEFAULT_PRIVACY_PATTERNS)

local MAX_FRAME_BYTES = 32 * 1024
local MAX_QUEUE_FRAMES = 500
local MAX_BATCH_RETRIES = 3
local MAX_PANIC_TRIES = 5
local ACK_TIMEOUT_SEC = 8
local STOP_TIMEOUT_SEC = 10
local MAX_CONTINUATION_LINES = 5

-- Only these GMCP fields ever leave the client (and only after 'mc gmcp on').
local GMCP_FIELDS = {
  ["Char.Vitals"] = { "hp", "maxhp", "max_hp", "mp", "maxmp", "mana", "maxmana", "max_mana",
    "mv", "maxmv", "max_mv", "move", "maxmove", "moves", "maxmoves", "sp", "maxsp", "ep", "maxep" },
  ["Char.Status"] = { "level", "class", "race", "position" },
  ["Room.Info"] = { "num", "vnum", "name", "zone", "area", "environment", "terrain", "exits" },
}

-- Internal runtime state (preserved across hot reloads if already initialized)
mudcast._state = mudcast._state or {
  status = "stopped", -- "stopped" | "pairing" | "live"
  pair_expires_at = 0,
  pair_interval = 2,
  effective_delay_sec = 0,
  seq = 0,
  batch_seq = 0,
  last_frame_ms = 0,
  hello_acked = false,
  queue = {},
  handlers = {},
  mud = "",
  mud_name = "",
  frames_sent = 0,
  lines_filtered = 0,
  pending_stop = false,
}

local state = mudcast._state

--------------------------------------------------------------------------------
-- Helpers: Console output, URL validation, time, encoding
--------------------------------------------------------------------------------

local function escCecho(s)
  return (tostring(s or ""):gsub("<", ""):gsub(">", ""))
end

local function say(color, msg)
  if type(cecho) == "function" then
    cecho("\n<" .. color .. ">[ MUDcast ] " .. escCecho(msg) .. "<reset>\n")
  end
end

local function info(msg) say("ansi_white", msg) end
local function warn(msg) say("yellow", msg) end
local function errMsg(msg) say("red", msg) end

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

--- Parse an http(s) URL. Plaintext http is accepted for loopback hosts only.
local function checkUrl(u)
  if u == "" or u:find("[%c%s\\]") then
    return false
  end
  local scheme, rest = u:match("^(https?)://(.+)$")
  if not scheme then
    return false
  end
  local authority = rest:match("^([^/?#]*)")
  if authority == "" or authority:find("@", 1, true) then
    return false
  end
  local host, port = authority:match("^%[([%x:%.]+)%](.*)$")
  if not host then
    host, port = authority:match("^([^:%[%]]+)(.*)$")
  end
  if not host or (port ~= "" and not port:match("^:%d+$")) then
    return false
  end
  host = host:lower()
  local loopback = host == "localhost" or host == "::1" or host:match("^127%.%d+%.%d+%.%d+$") ~= nil
  return scheme == "https" or loopback
end

--- Validate a hub base URL (https://, or http:// for loopback development only).
function mudcast.validateHubUrl(raw)
  local u = trim(raw)
  if u == "" then
    return nil, "Hub URL cannot be empty."
  end
  if not checkUrl(u) or u:find("[?#]") then
    return nil, "Hub URL must be https:// (http:// only for localhost or 127.0.0.1), without credentials, query, or spaces."
  end
  return (u:gsub("/+$", "")), nil
end

--- Check whether a URL returned by a hub is safe to pass to openUrl().
function mudcast.isSafeWebUrl(raw)
  return checkUrl(trim(raw))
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

local function after(sec, fn)
  if type(tempTimer) == "function" then
    return tempTimer(sec, fn)
  end
end

local function newSessionId()
  return string.format("mudlet-%d-%06d", os.time(), math.random(0, 999999))
end

-- Deliberately reads no profile or character name.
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

  return mud, host ~= "" and host or "Unknown MUD"
end

--------------------------------------------------------------------------------
-- ANSI SGR Reconstruction & Control Sequence Sanitization
--------------------------------------------------------------------------------

--- Strip OSC (including OSC 52), DCS, APC, PM, non-SGR CSI, and other controls.
function mudcast.stripUnsafeEscapes(s)
  if type(s) ~= "string" or s == "" then
    return ""
  end
  -- OSC: ESC ] ... BEL or ESC \
  s = s:gsub("\27%][^\7\27]*\7", "")
  s = s:gsub("\27%][^\7\27]*\27\\", "")
  -- DCS / APC / PM / SOS: ESC [P_^X] ... ESC \
  s = s:gsub("\27[P_%^X].-\27\\", "")
  -- Unterminated string sequences swallow the rest of the line.
  s = s:gsub("\27[%]P_%^X].*$", "")
  -- CSI: keep SGR only.
  s = s:gsub("\27%[([0-?]*)([ -/]*)([@-~])", function(params, inter, final)
    if final == "m" and inter == "" and params:match("^[%d;:]*$") then
      return "\27[" .. params .. "m"
    end
    return ""
  end)
  -- Stray ESC, other C0 controls (tab, CR, LF kept), and UTF-8 encoded C1.
  s = s:gsub("\27([^%[])", "%1")
  s = s:gsub("\27$", "")
  s = s:gsub("[%z\1-\8\11\12\14-\26\28-\31\127]", "")
  s = s:gsub("\194[\128-\159]", "")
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
  local lower = plainLine:lower():gsub("%s+", " ")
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

  return plain, mudcast.stripUnsafeEscapes(ansi)
end

--------------------------------------------------------------------------------
-- Frame Queueing & Batch Ingest (/v1/ingest/batch)
--
-- Ordering invariant: at most one normal batch is in flight, so controls can never
-- overtake older data. Only panic bypasses it, with a higher seq, so the hub
-- discards any older batch that arrives afterwards. Nothing else is posted while
-- a panic is unresolved, otherwise the hub could deduplicate the panic itself.
--------------------------------------------------------------------------------

local scheduleStopTimeout, resetSessionState, batchFailed

local function panicUnresolved()
  return state.panic ~= nil and state.panic.status ~= "confirmed"
end

local function buildHello()
  local cols, rows = 80, 28
  if type(getWindowWrap) == "function" then
    local ok, w = pcall(getWindowWrap, "main")
    if ok and type(w) == "number" and w >= 20 and w <= 400 then
      cols = math.floor(w)
    end
  end

  local consent = state.consent or {}
  local title = consent.title or ""
  return {
    type = "hello",
    protocol = mudcast.protocol,
    meta = {
      stream_id = state.stream_id,
      session_id = state.session_id,
      title = title ~= "" and title or (state.mud_name .. " (Mudlet)"),
      mud = state.mud,
      mud_name = state.mud_name,
      broadcaster = state.broadcaster or "",
      broadcaster_type = "human",
      character = consent.character or "",
      capabilities = {
        verified_mud = false,
        privacy_mode = "heuristic",
        delay_enforced = false,
        profiles = { "basic" },
      },
      retention = {
        allow_clips = consent.allow_clips == true,
        allow_vod = consent.allow_vod == true,
      },
      term = {
        cols = cols,
        rows = rows,
        source_encoding = "utf-8",
      },
      delay_sec = state.effective_delay_sec,
    },
  }
end

local function addFrame(code, data)
  local t = nowMs()
  local dt = 0
  if state.last_frame_ms > 0 then
    dt = math.max(0, t - state.last_frame_ms)
  end
  state.last_frame_ms = t
  state.seq = state.seq + 1
  return { seq = state.seq, dt_ms = dt, code = code, data = data }
end

function mudcast._enqueueFrame(code, data)
  if state.status ~= "live" or panicUnresolved() then
    return false
  end

  -- Enforce 32 KB frame payload cap, cutting on a UTF-8 boundary.
  if code == "o" and type(data) == "string" and #data > MAX_FRAME_BYTES - 64 then
    local cut = MAX_FRAME_BYTES - 64
    while cut > 0 and (data:byte(cut + 1) or 0) >= 128 and (data:byte(cut + 1) or 0) < 192 do
      cut = cut - 1
    end
    data = mudcast.stripUnsafeEscapes(data:sub(1, cut)) .. "\27[0m\r\n"
  end

  -- On overflow drop the oldest content frame, never a control frame.
  if #state.queue >= MAX_QUEUE_FRAMES then
    for i, f in ipairs(state.queue) do
      if f.code == "o" or f.code == "g" then
        table.remove(state.queue, i)
        state.frames_dropped = (state.frames_dropped or 0) + 1
        break
      end
    end
  end

  state.queue[#state.queue + 1] = addFrame(code, data)
  return true
end

local function enqueueStatus(extra)
  local data = { mask = mudcast.mask, delay_sec = state.effective_delay_sec }
  for k, v in pairs(extra or {}) do
    data[k] = v
  end
  return mudcast._enqueueFrame("s", data)
end

local function postJson(path, obj)
  local headers = { ["Content-Type"] = "application/json" }
  if state.access_token and state.access_token ~= "" then
    headers["Authorization"] = "Bearer " .. state.access_token
  end
  postHTTP(jsonEncode(obj), (state.session_hub or mudcast.hub_url) .. path, headers)
end

local function newBatch(frames, includeHello, tag)
  state.batch_seq = state.batch_seq + 1
  local req = {
    batch_id = string.format("%s-%s%d", state.session_id, tag or "", state.batch_seq),
    stream_id = state.stream_id,
    session_id = state.session_id,
  }
  if includeHello then
    req.hello = buildHello()
  end
  if #frames > 0 then
    req.frames = frames
  end
  return req
end

local function sendInFlight(inflight)
  inflight.attempt = inflight.attempt + 1
  inflight.waiting = true
  local attempt = inflight.attempt
  postJson("/v1/ingest/batch", inflight.req)
  after(ACK_TIMEOUT_SEC, function()
    if state.in_flight == inflight and inflight.attempt == attempt then
      batchFailed("no acknowledgement")
    end
  end)
end

batchFailed = function(reason)
  local inflight = state.in_flight
  if not inflight or not inflight.waiting then
    return
  end
  inflight.waiting = false
  if inflight.retries < MAX_BATCH_RETRIES then
    inflight.retries = inflight.retries + 1
    after(0.5 * inflight.retries, function()
      if state.status == "live" and state.in_flight == inflight then
        sendInFlight(inflight)
      end
    end)
    return
  end

  state.in_flight = nil
  if state.pending_stop then
    resetSessionState()
    warn("Stopped locally. The hub did NOT confirm the stop (" .. reason .. "). Buffered text may still publish.")
    return
  end
  -- Fail closed: an undelivered control (mask, delay) must not be followed by data.
  mudcast.mask = "blackout"
  state.queue = {}
  errMsg("Delivery failed (" .. reason .. "). Capture is now blacked out. Earlier buffered text may still publish. Use 'mc panic' to purge, 'mc unmask' to resume, or 'mc stop'.")
end

function mudcast.flush()
  if state.status ~= "live" or panicUnresolved() or state.in_flight ~= nil then
    return
  end
  if #state.queue == 0 then
    return
  end

  local frames = state.queue
  state.queue = {}
  local includeHello = not state.hello_acked
  local inflight = {
    req = newBatch(frames, includeHello),
    frame_count = #frames,
    hello = includeHello,
    retries = 0,
    attempt = 0,
  }
  inflight.batch_id = inflight.req.batch_id
  for _, f in ipairs(frames) do
    if f.code == "x" then
      inflight.exit = true
    end
  end
  state.in_flight = inflight
  sendInFlight(inflight)
end

local function scheduleFlushTimer()
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil
  if state.status ~= "live" then
    return
  end
  local sec = math.max(0.05, (tonumber(mudcast.batch_interval_ms) or 250) / 1000)
  state.flush_timer_id = after(sec, function()
    state.flush_timer_id = nil
    mudcast.flush()
    if state.status == "live" then
      scheduleFlushTimer()
    end
  end)
end

local function sendExit()
  mudcast._enqueueFrame("x", { reason = "stopped" })
  mudcast.flush()
  scheduleStopTimeout()
end

scheduleStopTimeout = function()
  local session = state.session_id
  after(STOP_TIMEOUT_SEC, function()
    if state.pending_stop and state.session_id == session and not panicUnresolved() then
      resetSessionState()
      warn("Stopped locally. The hub did NOT confirm the stop.")
    end
  end)
end

local function sendPanic()
  local p = state.panic
  p.tries = p.tries + 1
  local try = p.tries
  -- A fresh batch ID and seq per attempt makes "accepted >= 1" unambiguous.
  local frame = addFrame("p", { reason = "user_panic" })
  local req = newBatch({ frame }, not state.hello_acked or try > 1, "p")
  p.ids[req.batch_id] = true
  postJson("/v1/ingest/batch", req)
  after(math.min(2 ^ try, ACK_TIMEOUT_SEC), function()
    if state.panic ~= p or p.status ~= "requested" or p.tries ~= try then
      return
    end
    if try < MAX_PANIC_TRIES then
      sendPanic()
    else
      p.status = "unconfirmed"
      errMsg("PANIC NOT CONFIRMED. Earlier buffered text may still publish. Local capture stays off. Run 'mc panic' to retry.")
    end
  end)
end

--------------------------------------------------------------------------------
-- Capture Hooks: Lines & GMCP
--------------------------------------------------------------------------------

local function capturing()
  return state.status == "live" and not state.pending_stop
    and mudcast.mask ~= "blackout" and not panicUnresolved()
end

-- A private message that opens a quote without closing it is assumed to wrap.
local function opensQuote(plain)
  local q = plain:match("[,:]?%s(['\"])")
  return q ~= nil and not plain:match(q .. "[%.%!%?]?%s*$")
end

--- Called by the catch-all Mudlet trigger on every incoming line.
function mudcast.onLine()
  if not capturing() then
    return
  end

  local plain, ansi = mudcast.captureCurrentLine()
  if (state.private_lines_left or 0) > 0 then
    state.private_lines_left = state.private_lines_left - 1
    if plain:match("['\"][%.%!%?]?%s*$") then
      state.private_lines_left = 0
    end
    state.lines_filtered = state.lines_filtered + 1
    return
  end
  if mudcast.isPrivateLine(plain) then
    state.private_lines_left = opensQuote(plain) and MAX_CONTINUATION_LINES or 0
    state.lines_filtered = state.lines_filtered + 1
    return
  end

  mudcast._enqueueFrame("o", ansi .. "\r\n")
end

--- Called by anonymous GMCP event handlers for standard packages.
function mudcast._onGmcp(pkg)
  if not capturing() or not (state.consent and state.consent.share_gmcp) then
    return
  end
  if mudcast.mask == "map" and pkg:sub(1, 5) == "Room." then
    return
  end
  local allowed = GMCP_FIELDS[pkg]
  local section, sub = pkg:match("^([^%.]+)%.(.+)$")
  if not allowed or type(gmcp) ~= "table" or type(gmcp[section]) ~= "table" then
    return
  end
  local payload = gmcp[section][sub]
  if type(payload) ~= "table" then
    return
  end
  local out, any = {}, false
  for _, key in ipairs(allowed) do
    if payload[key] ~= nil then
      out[key] = payload[key]
      any = true
    end
  end
  if any then
    mudcast._enqueueFrame("g", { pkg = pkg, data = out })
  end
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

resetSessionState = function()
  -- Keep a finished session in memory so 'mc panic' can still purge its delay ring.
  if state.status == "live" and state.session_id and (state.effective_delay_sec or 0) > 0 then
    state.previous = {
      stream_id = state.stream_id, session_id = state.session_id,
      access_token = state.access_token, broadcaster = state.broadcaster,
      session_hub = state.session_hub, mud = state.mud, mud_name = state.mud_name,
      consent = state.consent, seq = state.seq, batch_seq = state.batch_seq,
      last_frame_ms = state.last_frame_ms,
      hello_acked = state.hello_acked, effective_delay_sec = state.effective_delay_sec,
    }
  end
  clearPairingState()
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil
  state.status = "stopped"
  state.confirm = nil
  state.consent = nil
  state.access_token = nil
  state.broadcaster = nil
  state.stream_id = nil
  state.session_id = nil
  state.session_hub = nil
  state.watch_url = nil
  state.effective_delay_sec = 0
  state.seq = 0
  state.batch_seq = 0
  state.last_frame_ms = 0
  state.hello_acked = false
  state.queue = {}
  state.in_flight = nil
  state.panic = nil
  state.clip_pending = false
  state.private_lines_left = 0
  state.frames_sent = 0
  state.frames_dropped = 0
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
    resetSessionState()
    warn("Pairing code expired. Run 'mc live' to try again.")
    return
  end

  postHTTP(jsonEncode({ device_code = state.device_code }), mudcast.hub_url .. "/v1/device/token",
    { ["Content-Type"] = "application/json" })
end

local function scheduleNextPoll()
  if state.status ~= "pairing" then
    return
  end
  killTimerSafe(state.pair_timer_id)
  state.pair_timer_id = after(math.max(1, tonumber(state.pair_interval) or 2), mudcast._pollDeviceToken)
end

local function showLink(label, url, field, hint)
  if mudcast.isSafeWebUrl(url) and type(cechoLink) == "function" then
    state[field] = url
    cecho("<ansi_white>[ MUDcast ] " .. label .. ": <reset>")
    cechoLink("<cyan>" .. escCecho(url) .. "<reset>\n", "openUrl(mudcast._state." .. field .. ")", hint, true)
  else
    info(label .. ": " .. tostring(url))
  end
end

local function startBroadcastSession(tokenResp)
  clearPairingState()
  state.status = "live"
  state.access_token = tokenResp.access_token
  state.broadcaster = tokenResp.broadcaster or ""
  state.stream_id = tokenResp.stream_id
  state.session_id = newSessionId()
  state.session_hub = mudcast.hub_url
  state.effective_delay_sec = state.consent.delay_sec
  state.seq = 0
  state.batch_seq = 0
  state.last_frame_ms = nowMs()
  state.hello_acked = false
  state.queue = {}
  state.in_flight = nil
  state.panic = nil
  state.previous = nil
  state.clip_pending = false
  state.private_lines_left = 0
  state.frames_sent = 0
  state.frames_dropped = 0
  state.lines_filtered = 0
  state.pending_stop = false
  mudcast.mask = "none"

  state.watch_url = mudcast.hub_url .. "/?stream=" .. urlEncode(state.stream_id)
  -- The hub's answer is what counts: an older hub that names no visibility approved public.
  state.visibility = tokenResp.visibility == "unlisted" and "unlisted" or "public"

  info(string.format(
    "Capture on as %s (%ds delay, heuristic privacy filter). Waiting for the hub to accept the stream.",
    state.broadcaster ~= "" and state.broadcaster or state.stream_id,
    state.effective_delay_sec
  ))
  if state.visibility == "unlisted" then
    info("UNLISTED: only people with the Watch link can watch. It is not on the hub's live channels, stream list, clips or announcements. Anyone you give the link to can pass it on.")
  else
    info("PUBLIC: anyone can watch, and the stream is listed on the hub's live channels and public stream list while live.")
  end
  showLink("Watch", state.watch_url, "last_watch_url", "Open live stream in browser")

  -- The first batch always carries a non-empty frames array.
  enqueueStatus({ state = "live" })
  mudcast.flush()
  scheduleFlushTimer()
end

--------------------------------------------------------------------------------
-- HTTP Response Handlers (sysPostHttpDone / sysPostHttpError)
--------------------------------------------------------------------------------

local function isHubEndpoint(url, suffix)
  return url == (state.session_hub or mudcast.hub_url) .. suffix
end

local function isClipEndpoint(url)
  return state.stream_id ~= nil and isHubEndpoint(url, "/v1/streams/" .. urlEncode(state.stream_id) .. "/clips")
end

local function onBatchDone(resp)
  if type(resp) ~= "table" or type(resp.batch_id) ~= "string" then
    return
  end
  local p = state.panic
  if p and p.ids[resp.batch_id] then
    if p.status ~= "confirmed" and (tonumber(resp.accepted) or 0) >= 1 then
      p.status = "confirmed"
      state.hello_acked = true
      warn("Panic CONFIRMED by hub: unpublished delay buffer purged, blackout active. Text already published cannot be recalled. 'mc unmask' resumes.")
      if state.pending_stop then
        sendExit()
      end
    end
    return
  end
  local inflight = state.in_flight
  -- Stale, reordered, or invalidated acknowledgements never clear newer work.
  if not inflight or resp.batch_id ~= inflight.batch_id then
    return
  end
  state.in_flight = nil
  if inflight.hello and not state.hello_acked then
    state.hello_acked = true
    info("Hub accepted the stream.")
  end
  state.frames_sent = state.frames_sent + inflight.frame_count
  if type(resp.effective_delay_sec) == "number" then
    state.effective_delay_sec = resp.effective_delay_sec
  end
  if inflight.exit then
    resetSessionState()
    info("Stream stopped (hub acknowledged). Text already sent still publishes after its delay; 'mc panic' purges it.")
  elseif state.pending_stop then
    mudcast.flush()
  end
end

-- Mudlet passes (url, body) to sysPostHttpDone. The reverse order is also accepted.
function mudcast._onHttpDone(_, url, responseBody)
  if type(url) ~= "string" or not url:match("^https?://[^%s]+$") then
    url, responseBody = responseBody, url
  end
  if type(url) ~= "string" then
    return
  end

  -- 0. POST /v1/device/revoke (204: token dead, stream stopped)
  if state.revoke_pending and url == state.revoke_pending.url then
    state.revoke_pending = nil
    resetSessionState()
    state.previous = nil -- the old token can no longer publish a panic
    info("Ingest token revoked at the hub. The stream is stopped and the token cannot publish again; run 'mc live' to pair again.")
    return
  end

  -- 1. POST /v1/device/code
  if isHubEndpoint(url, "/v1/device/code") then
    if state.status ~= "pairing" then
      return
    end
    local resp = jsonDecode(responseBody)
    if not resp or not resp.device_code or not resp.user_code then
      resetSessionState()
      errMsg("Unexpected pairing response from hub.")
      return
    end

    state.device_code = resp.device_code
    state.user_code = resp.user_code
    state.verify_url = resp.verification_uri_complete or resp.verification_uri
    if not mudcast.isSafeWebUrl(state.verify_url) then
      state.verify_url = mudcast.hub_url .. "/pair"
    end
    state.pair_interval = math.max(1, tonumber(resp.interval) or 2)
    state.pair_expires_at = os.time() + math.max(30, tonumber(resp.expires_in) or 300)

    info(string.format("Pairing code: %s (expires in %ds)", tostring(state.user_code),
      math.floor(tonumber(resp.expires_in) or 300)))
    showLink("Approve in browser", state.verify_url, "last_pair_url", "Open MUDcast pairing page")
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
    resetSessionState()
    errMsg("Pairing failed: " .. tostring(resp and (resp.error_description or resp.error) or "invalid token response"))
    return
  end

  -- 3. POST /v1/ingest/batch
  if isHubEndpoint(url, "/v1/ingest/batch") then
    onBatchDone(jsonDecode(responseBody))
    return
  end

  -- 4. POST /v1/streams/<id>/clips
  if isClipEndpoint(url) then
    state.clip_pending = false
    local resp = jsonDecode(responseBody)
    local full = resp and resp.clip_url
    if type(full) == "string" and full:match("^/[^/\\]") then
      full = state.session_hub .. full
    end
    if type(full) == "string" and mudcast.isSafeWebUrl(full) then
      showLink("Clip saved", full, "last_clip_url", "Open clip in browser")
    else
      warn("Clip NOT confirmed: the hub returned no usable clip link.")
    end
  end
end

function mudcast._onHttpError(_, errorText, url, responseBody)
  if type(url) ~= "string" then
    return
  end

  -- 0. POST /v1/device/revoke failed: token may still be valid.
  if state.revoke_pending and url == state.revoke_pending.url then
    state.revoke_pending = nil
    errMsg("Token revocation FAILED (" .. tostring(errorText) .. "). The token may still be valid until it expires (24 hours after approval); run 'mc revoke' to retry.")
    return
  end

  -- 1. POST /v1/device/code
  if isHubEndpoint(url, "/v1/device/code") then
    if state.status ~= "pairing" then
      return
    end
    resetSessionState()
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
      elseif parsed.error == "slow_down" then
        state.pair_interval = (tonumber(state.pair_interval) or 2) + 2
        scheduleNextPoll()
      else
        resetSessionState()
        errMsg("Pairing ended (" .. tostring(parsed.error) .. "): " .. tostring(parsed.error_description or ""))
      end
      return
    end

    -- Older Mudlet builds omit responseBody on 400: keep polling until expiry.
    local errLower = tostring(errorText or ""):lower()
    if os.time() < state.pair_expires_at and (errLower:find("400") or errLower:find("bad request")) then
      scheduleNextPoll()
      return
    end

    resetSessionState()
    errMsg("Pairing poll failed: " .. tostring(errorText))
    return
  end

  -- 3. POST /v1/ingest/batch
  if isHubEndpoint(url, "/v1/ingest/batch") then
    if state.status ~= "live" then
      return
    end
    local errLower = tostring(errorText or ""):lower()
    if errLower:find("401") or errLower:find("unauthorized") or errLower:find("requires authentication") then
      local unresolved = panicUnresolved()
      resetSessionState()
      state.previous = nil
      errMsg("Ingest token rejected (401). Capture stopped; run 'mc live' to re-pair."
        .. (unresolved and " PANIC NOT CONFIRMED: buffered text may still publish." or ""))
      return
    end
    -- Errors carry no batch ID. While panicking, its own retry timer decides.
    if not panicUnresolved() then
      batchFailed(tostring(errorText))
    end
    return
  end

  -- 4. POST /v1/streams/<id>/clips
  if isClipEndpoint(url) then
    state.clip_pending = false
    warn("Clip NOT saved: hub returned an error: " .. tostring(errorText))
  end
end

--------------------------------------------------------------------------------
-- Public Commands
--------------------------------------------------------------------------------

local function parseDelay(raw)
  local text = trim(raw)
  if not text:match("^%d+$") or tonumber(text) > 86400 then
    return nil
  end
  return tonumber(text)
end

function mudcast.preview()
  local c = state.consent or state.confirm
  if not c then
    info("Nothing is being shared. 'mc live' shows exactly what would leave this client.")
    return
  end
  local function yn(v) return v and "ON" or "off" end
  local lines = {
    "REVIEW: what will leave your computer.",
    "Hub: " .. mudcast.hub_url,
    "MUD: " .. c.mud .. " (" .. c.mud_name .. ")",
    "Title: " .. (c.title ~= "" and c.title or (c.mud_name .. " (Mudlet)")),
    "Character name: " .. (c.character ~= "" and c.character or "not shared"),
    "Public name: chosen when you approve in the browser",
    "Delay: " .. c.delay_sec .. "s. Terminal width and line timing are also sent.",
    "Text: EVERY incoming line, with colors, unless the heuristic filter recognizes it. Unrecognized private text WILL be published.",
    "Listing: PUBLIC by default. Anyone can watch, and the stream is listed on the hub's live channels and public stream list while live.",
    "When you approve in the browser you can choose Unlisted instead: only people with the link can watch, and nothing is listed.",
    "Party/group chat: " .. (mudcast.include_party_chat and "INCLUDED" or "excluded when recognized"),
    "GMCP (vitals, level/class/race, room): " .. yn(c.share_gmcp),
    "Clips that viewers can save: " .. yn(c.allow_clips),
    "Video on demand: " .. yn(c.allow_vod),
  }
  info(table.concat(lines, "\n[ MUDcast ] "))
end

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
    local d = parseDelay(delayArg)
    if not d then
      errMsg("Delay must be whole seconds from 0 to 86400 (e.g. 'mc live 60').")
      return
    end
    mudcast.delay_sec = d
  end

  local validHub, hubErr = mudcast.validateHubUrl(mudcast.hub_url)
  if not validHub then
    errMsg(hubErr)
    return
  end
  mudcast.hub_url = validHub

  local mud, mudName = resolveConnectionMeta()
  state.confirm = {
    mud = mud,
    mud_name = mudName,
    title = trim(mudcast.title),
    character = trim(mudcast.character),
    delay_sec = math.max(0, math.floor(tonumber(mudcast.delay_sec) or 30)),
    share_gmcp = mudcast.share_gmcp == true,
    allow_clips = mudcast.allow_clips == true,
    allow_vod = mudcast.allow_vod == true,
  }
  mudcast.preview()
  info("Type 'mc confirm' to pair and start, or 'mc stop' to cancel.")
end

function mudcast.confirm()
  local c = state.confirm
  if state.status ~= "stopped" or not c then
    warn("Nothing to confirm. Run 'mc live' first.")
    return
  end
  state.confirm = nil
  state.consent = c
  state.previous = nil
  state.session_hub = nil
  state.status = "pairing"

  info("Requesting pairing code from " .. mudcast.hub_url .. "...")

  postHTTP(jsonEncode({
    mud = c.mud,
    mud_name = c.mud_name,
    character = c.character,
    title = c.title,
    broadcaster_type = "human",
    client = "mudlet",
    -- Client-reported disclosure for the hub pairing page, matching
    -- the preview above and the ingest hello. This client is always
    -- heuristic and never origin-attested, so verified_mud stays false
    -- (the hub also forces it false for every device-code request).
    delay_sec = c.delay_sec,
    privacy_mode = mudcast.privacy_mode,
    verified_mud = false,
    allow_clips = c.allow_clips,
    allow_vod = c.allow_vod,
    gmcp = c.share_gmcp,
  }), mudcast.hub_url .. "/v1/device/code", { ["Content-Type"] = "application/json" })
end

-- Revoke the ingest token at the hub. Unlike 'mc stop' (which only
-- ends this session and leaves the 24-hour token usable, e.g. for
-- 'mc panic' after stopping), revocation kills the token and stops
-- the stream hub-side. The token travels only in the Authorization
-- header, never in a URL.
function mudcast.revoke()
  if state.revoke_pending then
    warn("Token revocation already in progress. Wait for the hub to answer.")
    return
  end
  local token, hub
  if state.status == "live" and state.access_token and state.access_token ~= "" then
    token, hub = state.access_token, state.session_hub or mudcast.hub_url
  elseif state.previous and state.previous.access_token and state.previous.access_token ~= "" then
    token, hub = state.previous.access_token, state.previous.session_hub or mudcast.hub_url
  else
    warn("No ingest token to revoke. Run 'mc live' to pair first. ('mc stop' alone does not revoke the 24-hour token.)")
    return
  end
  local origin = hub:match("^(https?://[^/]+)")
  if not origin then
    errMsg("Cannot revoke: invalid hub URL.")
    return
  end
  state.revoke_pending = { url = hub .. "/v1/device/revoke" }
  postHTTP("", state.revoke_pending.url, {
    ["Content-Type"] = "application/json",
    ["Authorization"] = "Bearer " .. token,
    ["Origin"] = origin,
  })
  info("Revoking ingest token at the hub...")
end

function mudcast.stop()
  if state.status == "pairing" or (state.status == "stopped" and state.confirm) then
    resetSessionState()
    info("Cancelled. Nothing is being shared.")
    return
  end
  if state.status ~= "live" then
    info("Not currently broadcasting.")
    return
  end

  if state.pending_stop then
    local unresolved = panicUnresolved()
    resetSessionState()
    warn("Abandoned waiting for the hub."
      .. (unresolved and " PANIC NOT CONFIRMED: buffered text may still publish. 'mc panic' retries." or " Stop NOT confirmed."))
    return
  end

  state.pending_stop = true -- capture is off from this moment
  killTimerSafe(state.flush_timer_id)
  state.flush_timer_id = nil
  state.queue = {} -- unsent text is discarded, not released

  if panicUnresolved() then
    warn("Capture stopped. Stop will be sent after the panic is confirmed. 'mc stop' again abandons it.")
    return
  end
  info("Capture stopped. Waiting for the hub to acknowledge. Text already sent still publishes after its delay.")
  sendExit()
end

local function requireLive()
  if state.status ~= "live" or state.pending_stop then
    warn("Not currently live. Start with 'mc live'.")
    return false
  end
  if panicUnresolved() then
    warn("Panic is not confirmed yet. Capture stays off. Use 'mc panic' to retry or 'mc stop'.")
    return false
  end
  return true
end

local function setMask(mask)
  mudcast.mask = mask
  if mask == "blackout" then
    state.queue = {}
  end
  state.private_lines_left = 0
  enqueueStatus()
  mudcast.flush()
end

function mudcast.toggleMask()
  if not requireLive() then
    return
  end
  if mudcast.mask == "blackout" then
    warn("Blackout is active. Use 'mc unmask' first.")
    return
  end
  setMask(mudcast.mask == "map" and "none" or "map")
  if mudcast.mask == "map" then
    info("Map mask ON (Room.Info not sent). Terminal text, including room names, is still shared.")
  else
    info("Mask OFF.")
  end
end

function mudcast.unmask()
  if not requireLive() then
    return
  end
  if state.panic then
    state.panic.lifted = true
  end
  setMask("none")
  info("Capture resumed. Mask OFF.")
end

function mudcast.toggleBlackout()
  if not requireLive() then
    return
  end
  if mudcast.mask == "blackout" then
    -- A toggle must not reopen capture after a panic by accident.
    if state.panic and not state.panic.lifted then
      warn("Blackout from your panic stays until you type 'mc unmask'.")
      return
    end
    mudcast.unmask()
    return
  end
  setMask("blackout")
  warn("BLACKOUT ON: nothing new is captured. Text already sent still publishes; use 'mc panic' to purge it.")
end

function mudcast.panic()
  if state.status == "pairing" or (state.status == "stopped" and state.confirm) then
    resetSessionState()
    warn("Cancelled. Nothing was shared in this attempt.")
    return
  end
  if state.status ~= "live" then
    local prev = state.previous
    if not prev then
      warn("Not currently broadcasting. No delayed session to purge.")
      return
    end
    -- Purge the delay ring of the session that just stopped.
    for k, v in pairs(prev) do
      state[k] = v
    end
    state.previous = nil
    state.status = "live"
    state.pending_stop = true
  end

  -- Local effect first: stop capture, drop unsent text, invalidate older writes.
  mudcast.mask = "blackout"
  state.queue = {}
  state.in_flight = nil
  state.private_lines_left = 0
  if not panicUnresolved() then
    state.panic = { ids = {} }
  end
  state.panic.status = "requested"
  state.panic.tries = 0
  state.panic.lifted = false
  warn("Local capture OFF. Panic purge requested, NOT YET CONFIRMED by the hub.")
  sendPanic()
end

function mudcast.clip(titleArg)
  if not requireLive() then
    return
  end
  if mudcast.mask == "blackout" then
    warn("Cannot create clip while blackout is active.")
    return
  end
  if not (state.consent and state.consent.allow_clips) then
    warn("Clips are off for this stream. 'mc clips on' applies to your next stream.")
    return
  end
  if not state.hello_acked or state.clip_pending then
    warn("Hub is still busy (stream or earlier clip not confirmed). Try again shortly.")
    return
  end

  local title = trim(titleArg)
  mudcast._enqueueFrame("m", { label = title ~= "" and title or "Clip", kind = "clip" })
  mudcast.flush()

  state.clip_pending = true
  local session = state.session_id
  postJson("/v1/streams/" .. urlEncode(state.stream_id) .. "/clips", { title = title })
  after(ACK_TIMEOUT_SEC, function()
    if state.clip_pending and state.session_id == session then
      state.clip_pending = false
      warn("Clip NOT confirmed: no reply from the hub.")
    end
  end)
  info(string.format("Clip requested. It covers only what viewers have already seen (about %ds behind you). Not saved until a link appears.",
    state.effective_delay_sec))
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
  state.confirm = nil
  state.previous = nil
  info("Hub URL set to: " .. mudcast.hub_url)
end

function mudcast.setDelay(secArg)
  local d = parseDelay(secArg)
  if not d then
    errMsg("Usage: mc delay <seconds, 0 to 86400> (e.g. 'mc delay 60').")
    return
  end
  if state.status == "live" then
    if not requireLive() then
      return
    end
    mudcast.delay_sec = d
    state.effective_delay_sec = d
    enqueueStatus()
    mudcast.flush()
    info(string.format("Delay %ds requested for text captured from now on (the hub may enforce a higher floor).", d))
    return
  end
  if state.status == "pairing" then
    warn("Cancel pairing ('mc stop') before changing the delay.")
    return
  end
  mudcast.delay_sec = d
  state.confirm = nil
  info(string.format("Stream delay set to %ds.", d))
end

local function setOption(field, label, arg)
  local value = trim(arg):lower()
  if value ~= "on" and value ~= "off" then
    info(label .. " is " .. (mudcast[field] and "on" or "off") .. ". Use 'on' or 'off'.")
    return
  end
  mudcast[field] = value == "on"
  state.confirm = nil
  if state.status == "stopped" then
    info(label .. " " .. value .. ".")
  elseif field == "share_gmcp" and value == "off" and state.consent then
    state.consent.share_gmcp = false
    for i = #state.queue, 1, -1 do
      if state.queue[i].code == "g" then
        table.remove(state.queue, i)
      end
    end
    info("GMCP sharing off now.")
  else
    warn(label .. " saved for your next stream. The current stream is unchanged; 'mc stop' ends it.")
  end
end

function mudcast.setCharacter(arg)
  local name = trim(arg)
  if name == "" then
    info("Public character name: " .. (mudcast.character ~= "" and mudcast.character or "not shared"))
    return
  end
  mudcast.character = name:lower() == "off" and "" or name:sub(1, 64)
  state.confirm = nil
  info(state.status == "stopped" and "Character name updated." or "Character name saved for your next stream.")
end

function mudcast.test(text)
  info(mudcast.isPrivateLine(trim(text)) and "Test: PRIVATE (heuristic match) — this line would be FILTERED." or "Test: PUBLIC (unclassified) — this line would be SHARED. Unclassified text can still be private; filtering is heuristic.")
end

function mudcast.status()
  local lines = {
    "Status: " .. tostring(state.status) .. (state.pending_stop and " (stopping, capture off)" or "")
      .. (state.status == "live" and not state.hello_acked and " (not yet accepted by hub)" or ""),
    "Hub: " .. tostring(mudcast.hub_url),
    "Privacy: heuristic (client-side filter; " .. tostring(state.lines_filtered) .. " lines filtered this session)",
    "Delay: " .. tostring(mudcast.delay_sec) .. "s" ..
      (state.status == "live" and (" (hub effective: " .. tostring(state.effective_delay_sec) .. "s)") or ""),
    "Mask: " .. tostring(mudcast.mask),
  }
  if state.panic then
    lines[#lines + 1] = "Panic: " .. state.panic.status
  end
  if state.status == "live" then
    lines[#lines + 1] = "Visibility: " .. (state.visibility == "unlisted" and "UNLISTED (link only, not listed)" or "PUBLIC (listed while live)")
    lines[#lines + 1] = "Stream ID: " .. tostring(state.stream_id)
    lines[#lines + 1] = "Watch URL: " .. tostring(state.watch_url)
    lines[#lines + 1] = string.format("Frames sent: %d (queued: %d, dropped: %d)",
      state.frames_sent, #state.queue, state.frames_dropped or 0)
  elseif state.status == "pairing" then
    lines[#lines + 1] = "Pairing code: " .. tostring(state.user_code or "pending")
  end
  info(table.concat(lines, "\n[ MUDcast ] "))
end

function mudcast.help()
  cecho("\n<ansi_white>[ MUDcast v" .. mudcast.version .. " ]" .. [[

  mc live [delay]      Preview what would be shared
  mc confirm           Accept the preview, pair in browser, start
  mc preview           Show the preview again
  mc stop              Stop capture and end the stream
  mc revoke            Revoke your ingest token at the hub (pair again to resume)
  mc panic             Stop capture and purge the unpublished delay buffer
  mc blackout          Toggle full blackout
  mc unmask            Resume after blackout, map mask, or panic
  mc mask              Toggle map mask (no Room.Info)
  mc clip [title]      Save a clip of what viewers have already seen
  mc delay <sec>       Set stream delay (default 30)
  mc gmcp on|off       Share vitals, status, and room data (default off)
  mc clips on|off      Let viewers save clips (default off)
  mc vod on|off        Allow video on demand (default off)
  mc character <name>  Public character name ('off' to hide, default off)
  mc test <line>       Check whether the filter would drop a line
  mc hub <url>         Self-hosted hub (https, or http on localhost)
  mc status            Show stream, delay, mask, panic, and filter status
  mc help              Show this help
  (All commands also accept 'mudcast <cmd>'.)
]] .. "<reset>")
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

  local handlers = {
    live = function() mudcast.live(rest) end,
    start = function() mudcast.live(rest) end,
    confirm = mudcast.confirm,
    preview = mudcast.preview,
    stop = mudcast.stop,
    revoke = mudcast.revoke,
    mask = mudcast.toggleMask,
    unmask = mudcast.unmask,
    blackout = mudcast.toggleBlackout,
    panic = mudcast.panic,
    clip = function() mudcast.clip(rest) end,
    hub = function() mudcast.setHub(rest) end,
    delay = function() mudcast.setDelay(rest) end,
    gmcp = function() setOption("share_gmcp", "GMCP sharing", rest) end,
    clips = function() setOption("allow_clips", "Clips", rest) end,
    vod = function() setOption("allow_vod", "Video on demand", rest) end,
    character = function() mudcast.setCharacter(rest) end,
    test = function() mudcast.test(rest) end,
    status = mudcast.status,
    help = mudcast.help,
  }
  local handler = handlers[cmd]
  if handler then
    handler()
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

function mudcast._onDisconnect()
  if state.status == "live" then
    if not state.pending_stop then
      mudcast.stop()
    end
  elseif state.status == "pairing" or state.confirm then
    resetSessionState()
  end
end

mudcast._on("http_done", "sysPostHttpDone", mudcast._onHttpDone)
mudcast._on("http_error", "sysPostHttpError", mudcast._onHttpError)
mudcast._on("gmcp_vitals", "gmcp.Char.Vitals", function() mudcast._onGmcp("Char.Vitals") end)
mudcast._on("gmcp_status", "gmcp.Char.Status", function() mudcast._onGmcp("Char.Status") end)
mudcast._on("gmcp_room", "gmcp.Room.Info", function() mudcast._onGmcp("Room.Info") end)
mudcast._on("disconnect", "sysDisconnectionEvent", mudcast._onDisconnect)
mudcast._on("uninstall", "sysUninstallPackage", function(_, name)
  if name == "mudcast" then
    mudcast._onDisconnect()
    mudcast._offAll()
  end
end)

if not mudcast._loaded_banner_shown then
  mudcast._loaded_banner_shown = true
  info("Loaded MUDcast v" .. mudcast.version .. " (universal pure-Lua). Type 'mc help' to get started.")
end
