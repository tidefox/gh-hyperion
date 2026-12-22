-- foreman.lua: the one long-running piece of Hyperion. Lua 5.1, run with `rex do`.
--
--   rex do rex/foreman.lua project=DIR lane=PATH/TO/lane.lua [interval=60] [claim=true]
--                          [max_lanes=N] [max_claims=N] [until=TIME | hours=H]
--                          [attended=false] [plan=true] [logfile=true] [model=MODEL] [effort=LEVEL] [hyp=hyp] [once=true] [dry=true]
--                          --for 12h
--
-- Every `interval` seconds, and whenever a harness exits, it looks at each lane this host
-- runs and carries out what `hyp tick` says. It decides nothing itself: `hyp tick` returns
-- an action and the ops that carry it out (hyp commands, keys and text for the pane, a
-- session reopen, a pane close), and this script runs them in order, stopping at the first
-- that fails. The decisions are Go code with tests (internal/foreman); a Lua `if` here
-- could only be syntax-checked.
--
-- When `hyp tick` names a time (recheck_seconds: a hookless lane's pane is idle but not yet
-- still long enough to count as a turn end), it looks at that one lane again then, instead of
-- at the next interval. It only schedules the look; `hyp tick` still decides.
--
-- Each tick it also leaves a board snapshot, <state>/<project>/snapshot.json, for readers such as
-- the TUI: `hyp status --snapshot` writes it atomically from the board read the tick makes
-- anyway, with the open pull requests and checks that each lane's `hyp tick` last saw. It costs
-- no GitHub call, and its "taken" time tells a reader how stale it is.
--
-- Pushes run off the tick's critical path: `hyp push` runs commands.pre_pr, which may take as
-- long as a lane's turn, so each is its own bounded background process (`rex.exec.start`), at
-- most MAX_PUSHES at once. While a lane's runs, its lane is not looked at; the other lanes and
-- the claims go on. A push past the cap is not queued: the lane is looked at again when a slot
-- frees, and `hyp tick` says again what to do. `hyp push` journals its own success or failure,
-- and holds a lock that keeps `hyp tick` and a second push off the lane, so a foreman started
-- while a push still runs does not start another. Stopping the script stops its pushes.
--
-- It keeps no state on disk. Which lanes exist comes from the board (a lane is an item whose Lane is
-- set), which of them this host runs from the journal, how each is doing from the heartbeat
-- and the pane, and what the pull request says from GitHub, all read again on every tick, so
-- the script may be stopped and started at any time and picks up where things stand.
--
--   project   the project directory (default: where `rex do` was run)
--   lane      path of rex/lane.lua, which opens a pane. Needed to resume a lane whose
--             harness has exited, and to claim the next item
--   interval  seconds between ticks (default 60)
--   claim      claim from Ready on start when a slot is free, and after a lane's pull request merges (default true)
--   max_lanes  at most N lanes running at once (1 to project.max_lanes; default $HYPERION_MAX_LANES, then adapter)
--   max_claims at most N claims in this run; past it, running lanes go on and nothing more is claimed
--   until      end time for claiming in this run (RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM, read in the host's zone)
--   hours      claiming window in hours from startup (mutually exclusive with until)
--   attended   let that claim take a human-gated item (default false)
--   plan      run `hyp plan` off the tick's critical path (default true); see below
--   logfile   also append the log to foreman.log in the state directory (default true)
--   effort    the Claude Code effort level for every claim: low, medium, high, xhigh or max (default $HYPERION_EFFORT)
--   model     the model for a claim (default $HYPERION_MODEL; pass model=auto to route by item, or omit when [models] route = true)
--   once      run one tick and stop
--   dry       print what each tick would do and run nothing
--
-- The queue: each tick, after the lanes, it polls any running `hyp plan` process and starts
-- the next one as its own bounded background process (`rex.exec.start`), so a tick never
-- waits for the planner. Whether the queue changed is not decided here: `hyp plan` keeps the
-- answer to a queue by a hash of it, so a run on a queue it has planned makes no call and
-- writes nothing, and it holds the claim lock from before the planner is asked until its
-- writes are done, so it never overlaps a claim or a plan run by hand. While a plan is
-- running, the foreman keeps watching lanes, starts no second plan, and holds any pending
-- claim until the plan finishes. It journals what it did (`plan`, `plan_fallback`, `shaped`).
-- A planner that is down gives a fallback and costs no tick: this script only logs when a
-- plan is running or finished.
--
-- Before a claim `hyp foreman can-claim` reads the checks on the head of the default branch.
-- While one has failed, nothing is claimed (logged once for each commit, with the failed
-- checks); claims go on by themselves once the head is no longer red. Running lanes, their
-- pushes and closes go on, and `hyp claim` by hand does not look.
--
-- Before a claim it fetches and fast-forwards the default branch with `hyp fetch --ff` (the
-- App, a read-only token), so `project.base` and the main checkout's adapter are current. A
-- transient fetch failure is logged and the claim goes ahead from what the checkout has. When
-- `--ff` refuses the checkout (exit 3: dirty, on another branch, detached HEAD or diverged), it
-- never resets or stashes: the foreman logs why and claims nothing until a person fixes it.
-- After a good fetch it runs `hyp adapter check`: an adapter on main that this hyp cannot read
-- (merged for a newer hyp) halts claims, logged once, until hyp is rebuilt; lanes go on.
--
-- What it never does: merge (no op can), advance an item under a gates.human label, or wait
-- on anything: every command it starts has a timeout, and a tick that is still running makes
-- the next one skip. Panes are found by their label, "hyp:<item id>", which lane.lua sets.
--
-- Rex notes this relies on: rex.on handlers register at top level; a misspelled event name
-- fails silently, so the script starts by opening and closing a throwaway pane and waiting
-- for the exit event, and refuses to run if it never arrives; commands go through rex.exec,
-- because io.popen and os.execute are blocked.

local TERMINAL = "com.superlogical.terminal.shell"
local args = rex.args or {}

local function truthy(v)
  return v == true or v == "true" or v == "1" or v == 1
end

local function falsy(v)
  return v == false or v == "false" or v == "0" or v == 0
end

local function trim(s)
  return (tostring(s or ""):gsub("^%s+", ""):gsub("%s+$", ""))
end

local project = args.project or os.getenv("PWD")
local hyp = args.hyp or "hyp"
local interval = tonumber(args.interval) or 60
local claim_next = not falsy(args.claim)
local attended = truthy(args.attended)
local plan_queue = not falsy(args.plan)
local model = trim(args.model or os.getenv("HYPERION_MODEL"))
local effort = trim(args.effort or os.getenv("HYPERION_EFFORT"))
local lane_script = args.lane
local dry = truthy(args.dry)
local once = truthy(args.once)
local max_lanes = nil
local max_claims = nil
local until_arg = trim(args["until"])
local hours_arg = trim(args.hours)

-- The log goes to standard output and is also appended to foreman.log in the project's state
-- directory ($XDG_STATE_HOME/hyperion/<project>/), so it outlives the terminal. The file is
-- opened by setup_log_file once the arguments are checked; until then, and after a failure,
-- a line goes to standard output only. A failure to write the file is printed once and never
-- stops the foreman.
local log_file = nil
local log_file_failed = false

local function log(...)
  local parts = {}
  for i = 1, select("#", ...) do
    parts[#parts + 1] = tostring((select(i, ...)))
  end
  local line = os.date("!%Y-%m-%dT%H:%M:%SZ") .. " foreman: " .. table.concat(parts, " ")
  print(line)
  if log_file then
    local ok, err = pcall(function()
      local good, werr = log_file:write(line .. "\n")
      if not good then
        error(tostring(werr), 0)
      end
      log_file:flush()
    end)
    if not ok then
      pcall(function() log_file:close() end)
      log_file = nil
      if not log_file_failed then
        log_file_failed = true
        print(os.date("!%Y-%m-%dT%H:%M:%SZ") .. " foreman: cannot write foreman.log (" .. tostring(err) ..
          "); logging to standard output only")
      end
    end
  end
end

local function die(msg)
  log("error: " .. msg)
  rex.stop(2)
  error(msg, 0)
end

if not project or project == "" then
  die("no project directory: pass project=DIR")
end
if interval < 5 then
  die("interval must be at least 5 seconds")
end
if claim_next and not lane_script then
  die("claim=true needs lane=PATH (the path of rex/lane.lua); pass claim=false to only watch")
end
if args.max_lanes ~= nil and trim(args.max_lanes) ~= "" then
  local n = tonumber(args.max_lanes)
  if not n or n < 1 or math.floor(n) ~= n then
    die("max_lanes must be a positive integer (up to project.max_lanes)")
  end
  max_lanes = n
end
if args.max_claims ~= nil and trim(args.max_claims) ~= "" then
  local n = tonumber(args.max_claims)
  if not n or n < 1 or math.floor(n) ~= n then
    die("max_claims must be a positive integer (pass claim=false to never claim)")
  end
  max_claims = n
end
if until_arg ~= "" and hours_arg ~= "" then
  die("pass either until or hours, not both")
end

-- run starts a command with a time limit and returns its result, or nil and why.
local function run(argv, opts)
  opts = opts or {}
  local r, err = rex.exec(argv, { cwd = project, stdin = opts.stdin, timeout = opts.timeout or 120 })
  if r == nil then
    return nil, tostring(err)
  end
  return r
end

local function decode(text)
  local value, err = rex.json.decode(text)
  if value == nil then
    return nil, tostring(err)
  end
  return value
end

-- hyp_json runs `hyp <args>` and returns what it printed, decoded.
local function hyp_json(hargs, opts)
  local argv = { hyp }
  for _, a in ipairs(hargs) do
    argv[#argv + 1] = a
  end
  local r, err = run(argv, opts)
  if r == nil then
    return nil, "cannot run " .. hyp .. ": " .. err
  end
  if not r.ok then
    local msg = trim(r.stderr)
    if msg == "" then
      msg = hyp .. " " .. tostring(hargs[1]) .. " exited " .. tostring(r.code)
    end
    return nil, msg
  end
  local v, derr = decode(r.stdout)
  if v == nil then
    return nil, hyp .. " " .. tostring(hargs[1]) .. " printed no JSON: " .. derr
  end
  return v
end

-- state_dir is $XDG_STATE_HOME/hyperion/<project> (a relative XDG_STATE_HOME is ignored, as
-- in the journal), where <project> is the adapter's project.name.
local function state_dir()
  local adapter, err = hyp_json({ "adapter", "check", "-C", project, "--json" }, { timeout = 30 })
  local name = adapter and adapter.project and adapter.project.name
  if type(name) ~= "string" or not name:match("^[A-Za-z0-9][A-Za-z0-9._-]*$") then
    return nil, "no project name from the adapter" .. (err and (": " .. tostring(err)) or "")
  end
  local root = os.getenv("XDG_STATE_HOME")
  if not root or root:sub(1, 1) ~= "/" then
    local home = os.getenv("HOME")
    if not home or home == "" then
      return nil, "no state directory: HOME is not set"
    end
    root = (home:gsub("/+$", "")) .. "/.local/state"
  end
  return (root:gsub("/+$", "")) .. "/hyperion/" .. name
end

-- setup_log_file opens foreman.log for appending, creating the state directory if needed. A
-- failure is printed once and the foreman goes on with standard output alone.
local function setup_log_file()
  if falsy(args.logfile) then
    return
  end
  local dir, err = state_dir()
  local f = nil
  if dir then
    local r, merr = run({ "mkdir", "-p", dir }, { timeout = 10 })
    if r == nil or not r.ok then
      err = "cannot create " .. dir .. ": " .. (r and trim(r.stderr) or tostring(merr))
    else
      f, err = io.open(dir .. "/foreman.log", "a")
      if not f then
        err = tostring(err)
      end
    end
  end
  if f then
    log_file = f
  else
    log_file_failed = true
    print(os.date("!%Y-%m-%dT%H:%M:%SZ") .. " foreman: cannot write foreman.log (" .. tostring(err) ..
      "); logging to standard output only")
  end
end

setup_log_file()

-- ---- the panes ----

-- panes maps each lane pane's label to its block id. Rex lists blocks as JSON for one
-- session at a time (it refuses `block ls --json` with no -s, and with --all), so this lists
-- the sessions and then the blocks of each: a lane's pane is found whichever session opened
-- it. A failed listing fails the whole map, so a pane is never reported missing by mistake.
local function panes()
  local r = run({ "rex", "session", "ls", "--json" }, { timeout = 20 })
  if r == nil or not r.ok then
    return nil, "rex session ls failed: " .. (r and trim(r.stderr) or "no rex")
  end
  local sv = decode(r.stdout)
  local map = {}
  for _, s in ipairs((sv and sv.sessions) or {}) do
    local br = run({ "rex", "block", "ls", "-s", s.session_id, "--json" }, { timeout = 20 })
    if br == nil or not br.ok then
      return nil, "rex block ls failed: " .. (br and trim(br.stderr) or "no rex")
    end
    local v = decode(br.stdout)
    for _, b in ipairs((v and v.blocks) or {}) do
      if b.label and b.label:sub(1, 4) == "hyp:" then
        map[b.label] = b.block_id
      end
    end
  end
  return map
end

-- pane_state is alive (its program runs), exited (the pane is still there, its harness is
-- not) or missing (no pane carries the lane's label).
local function pane_state(block)
  if not block then
    return "missing"
  end
  local r = run({ "rex", "block", "call", "-b", block, "process" }, { timeout = 20 })
  if r == nil or not r.ok then
    return "missing"
  end
  local v = decode(r.stdout)
  if v and v.child then
    return "alive"
  end
  return "exited"
end

-- tail keeps the last n lines of text: a pane holds its whole scrollback and the end is what
-- shows how the lane is doing.
local function tail(text, n)
  local lines = {}
  for line in (text .. "\n"):gmatch("([^\n]*)\n") do
    lines[#lines + 1] = line
  end
  if #lines <= n then
    return text
  end
  return table.concat(lines, "\n", #lines - n + 1, #lines)
end

local function capture(block)
  local r = run({ "rex", "capture", "-b", block, "--trim", "--unwrap" }, { timeout = 30 })
  if r == nil or not r.ok then
    return ""
  end
  return tail(r.stdout, 300)
end

-- ---- ops ----

local KEY_PAUSE = 1 -- seconds after a key press, before the next op
-- `hyp push` runs commands.pre_pr, and `hyp rebase` runs commands.verify and then pushes;
-- the adapter allows deadlines.lane_turn_minutes (30 by default) for each. The rest of a
-- hyp command is quick.
local HYP_TIMEOUT = 600
local PUSH_TIMEOUT = 7500

-- Only these hyp commands may be run from a plan; anything else is refused, as is anything
-- naming a merge. The plan comes from hyp, but this script does not take its word for it.
local ALLOWED = {
  brief = true, ["wake-decision"] = true, ["needs-you"] = true, ["in-review"] = true,
  board = true, lane = true, push = true, rebase = true, automerge = true, reviewer = true,
}

local function op_allowed(op)
  if op.op ~= "hyp" then
    return true
  end
  local argv = op.argv or {}
  if not ALLOWED[argv[1] or ""] then
    return false, "not a command the foreman runs: " .. tostring(argv[1])
  end
  for _, a in ipairs(argv) do
    if tostring(a):lower() == "merge" then
      return false, "the foreman never merges"
    end
  end
  return true
end

-- reopen starts the lane's harness again in its worktree, resuming its session with the
-- prompt (or starting a fresh session, for a failure wake or an escalation, when fresh is true), through
-- lane.lua. The lane is named by its item: lane.lua reads how to start it from hyp's record
-- in the state directory, never from the worktree.
local function reopen(item, prompt, fresh)
  if not lane_script then
    return false, "no lane=PATH: cannot reopen a harness"
  end
  local argv = { "rex", "do", lane_script, "reopen=" .. item, "project=" .. project, "hyp=" .. hyp, "prompt=" .. prompt, "--json" }
  if fresh then
    argv[#argv + 1] = "fresh=true"
  end
  local r, err = run(argv, { timeout = 60 })
  if r == nil or not r.ok then
    return false, "lane.lua failed: " .. (r and trim(r.stderr .. r.stdout) or tostring(err))
  end
  return true
end

-- ---- background pushes ----

local MAX_PUSHES = 2 -- so that parallel test suites do not overload the host
local PUSH_POLL = 5 -- seconds between looks at whether a push has ended

local pushes = {} -- by item id: { proc, row }, the pushes that run
local push_count = 0
local push_waiting = {} -- by item id: the row of a lane whose push found no free slot
local wait_logged = {} -- by item id: that wait has been logged
local poll_pending = false

-- start_push starts the lane's `hyp push` in the background, or notes that the lane waits for
-- a free slot. It returns false and why only when the process cannot be started.
local function start_push(argv, timeout, row)
  if push_count >= MAX_PUSHES then
    push_waiting[row.item] = row
    if not wait_logged[row.item] then
      log(row.item, "push waits: " .. push_count .. " pushes already running")
      wait_logged[row.item] = true
    end
    return true
  end
  local proc, err = rex.exec.start(argv, { cwd = project, timeout = timeout })
  if proc == nil then
    return false, tostring(err)
  end
  pushes[row.item] = { proc = proc, row = row, timeout = timeout }
  push_count = push_count + 1
  wait_logged[row.item] = nil
  log(row.item, "push running in the background (" .. push_count .. " of " .. MAX_PUSHES .. ")")
  return true
end

-- reap_push waits for the lane's push, which has normally ended, and logs how. It returns the
-- lane's row and whether the push succeeded.
local function reap_push(item)
  local push = pushes[item]
  pushes[item] = nil
  push_count = push_count - 1
  local r, err = push.proc:wait()
  local why = nil
  if r == nil then
    why = tostring(err)
  elseif r.timed_out then
    why = "timed out after " .. tostring(push.timeout) .. "s"
  elseif not r.ok then
    why = trim(r.stderr)
    if why == "" then
      why = trim(r.stdout)
    end
    if why == "" then
      why = hyp .. " push exited " .. tostring(r.code)
    end
  end
  if why then
    log(item, "stopped: op 1 (hyp) failed: " .. why)
  else
    log(item, "push finished")
  end
  return push.row, why == nil
end

local function running_pushes()
  local items = {}
  for item in pairs(pushes) do
    items[#items + 1] = item
  end
  table.sort(items)
  return items
end

-- reap_pushes reaps every push that has ended, without waiting for any, and returns the rows
-- of those that succeeded and how many ended.
local function reap_pushes()
  local rows, ended = {}, 0
  for _, item in ipairs(running_pushes()) do
    if not pushes[item].proc:running() then
      local row, good = reap_push(item)
      ended = ended + 1
      if good then
        rows[#rows + 1] = row
      end
    end
  end
  return rows, ended
end

-- run_ops carries out a plan's ops in order and stops at the first that fails. A push is
-- started and not waited for, and is the last op run: what follows it is for `hyp tick` to say
-- once it has ended.
local function run_ops(step, ctx)
  for i, op in ipairs(step.ops or {}) do
    local ok, why = op_allowed(op)
    if not ok then
      return false, why
    end
    local line = "  op " .. i .. ": " .. tostring(op.op)
    if op.op == "hyp" then
      line = line .. " " .. table.concat(op.argv or {}, " ")
    elseif op.op == "key" then
      line = line .. " " .. tostring(op.key)
    end
    log(line)
    if not dry then
      local good, err = true, nil
      if op.op == "hyp" then
        local argv = { hyp }
        for _, a in ipairs(op.argv or {}) do
          argv[#argv + 1] = a
        end
        local stdin = nil
        if op.stdin == "screen" then
          stdin = ctx.screen or ""
        end
        local timeout = HYP_TIMEOUT
        if op.argv[1] == "push" or op.argv[1] == "rebase" or op.argv[1] == "reviewer" then
          timeout = PUSH_TIMEOUT
        end
        if op.argv[1] == "push" then
          if ctx.follow_up then
            log("  left to the next tick")
            return true
          end
          good, err = start_push(argv, timeout, ctx.row)
          if good then
            return true
          end
        else
          local r, rerr = run(argv, { stdin = stdin, timeout = timeout })
          if r == nil then
            good, err = false, rerr
          elseif not r.ok then
            good, err = false, trim(r.stderr)
            if err == "" then
              err = trim(r.stdout)
            end
            if err == "" then
              err = hyp .. " " .. tostring(op.argv[1]) .. " exited " .. tostring(r.code)
            end
          elseif op.argv[1] == "automerge" then
            local out = trim(r.stdout)
            if out ~= "" then
              log("  " .. out:gsub("\n", " "))
            end
          end
        end
      elseif op.op == "send" then
        if not ctx.block then
          good, err = false, "no pane to type into"
        else
          local r, rerr = run({ "rex", "send", "-b", ctx.block }, { stdin = op.text or "", timeout = 20 })
          good, err = r ~= nil and r.ok, rerr or (r and trim(r.stderr))
        end
      elseif op.op == "key" then
        if not ctx.block then
          good, err = false, "no pane to press a key in"
        else
          local r, rerr = run({ "rex", "send-key", "-b", ctx.block, tostring(op.key) }, { timeout = 20 })
          good, err = r ~= nil and r.ok, rerr or (r and trim(r.stderr))
          -- A full-screen harness reads Escape followed at once by a letter as Alt+letter, which
          -- eats both; a pause lets the key stand alone.
          rex.sleep(KEY_PAUSE)
        end
      elseif op.op == "close_pane" then
        if ctx.block then
          local r, rerr = run({ "rex", "block", "close", ctx.block }, { timeout = 20 })
          good, err = r ~= nil and r.ok, rerr or (r and trim(r.stderr))
          ctx.block = nil
        end
      elseif op.op == "reopen" then
        if ctx.block then
          run({ "rex", "block", "close", ctx.block }, { timeout = 20 }) -- the exited pane
          ctx.block = nil
        end
        good, err = reopen(ctx.item or "", op.prompt or "", truthy(op.fresh))
      else
        good, err = false, "unknown op " .. tostring(op.op)
      end
      if not good then
        return false, "op " .. i .. " (" .. tostring(op.op) .. ") failed: " .. tostring(err)
      end
    end
  end
  return true
end

-- Per-run claim budget state. Pause and halt are stored in the project's state directory and
-- read by Go (`hyp foreman can-claim` and `hyp tick`) before every claim; running lanes are
-- never killed to enforce either. A halt also holds every lane: `hyp tick` plans no act for
-- one while it stands, so the script has nothing to carry out until `hyp foreman resume`.
local claims = 0
local budget_until = ""
local want_claim = false
-- The claim loop's idle state (`hyp foreman can-claim`, try_claim): when a claim last answered
-- that nothing was claimable, and the Ready key then. Go decides when to try again.
local idle_since = ""
local idle_ready = ""
local closed_now = 0
local announced_stop = nil
local announced_pause = nil
local announced_quota = nil
local announced_claim_quota = nil
local announced_ff = nil
local announced_skew = nil
local announced_base = nil

local function status_args()
  -- --snapshot: the board that status reads anyway is also written to snapshot.json in the state
  -- directory (with each lane's pull request as its last `hyp tick` saw it), so a reader such as
  -- the TUI needs no GitHub call. The tick makes no call for it. A dry run writes nothing.
  local hargs = { "status", "-C", project, "--no-checks", "--json" }
  if not dry then
    hargs[#hargs + 1] = "--snapshot"
  end
  if max_lanes then
    hargs[#hargs + 1] = "--max-lanes"
    hargs[#hargs + 1] = tostring(max_lanes)
  end
  return hargs
end

local function can_claim_args(initial, running)
  local hargs = { "foreman", "can-claim", "-C", project, "--claims", tostring(claims), "--json" }
  if max_claims then
    hargs[#hargs + 1] = "--max-claims"
    hargs[#hargs + 1] = tostring(max_claims)
  end
  if running ~= nil then
    hargs[#hargs + 1] = "--running"
    hargs[#hargs + 1] = tostring(running)
    if max_lanes then
      hargs[#hargs + 1] = "--max-lanes"
      hargs[#hargs + 1] = tostring(max_lanes)
    end
  end
  if initial then
    if until_arg ~= "" then
      hargs[#hargs + 1] = "--until"
      hargs[#hargs + 1] = until_arg
    elseif hours_arg ~= "" then
      local dur = hours_arg
      if tonumber(dur) then
        dur = dur .. "h"
      end
      hargs[#hargs + 1] = "--for"
      hargs[#hargs + 1] = dur
    end
  elseif budget_until ~= "" then
    hargs[#hargs + 1] = "--until"
    hargs[#hargs + 1] = budget_until
  end
  return hargs
end

local function quota_key(gate)
  local q = gate and gate.quota
  if q then
    local state = "limit"
    if q.missing then
      state = "missing"
    elseif q.stale then
      state = "stale"
    elseif q.gate == "parked" then
      state = tostring(q.resets_at or "parked")
    end
    return tostring(q.pool or "") .. "|" .. tostring(q.window or "") .. "|" .. tostring(q.gate or "") .. "|" .. state
  end
  return tostring((gate and (gate.reason or gate.stopped_by)) or "quota")
end

-- check_claim_gate asks Go whether claiming is allowed right now (project pause, max_claims,
-- end time, host quota gates). Errors fail closed so a broken state file never causes a claim.
local function check_claim_gate()
  local gate, err = hyp_json(can_claim_args(false), { timeout = 30 })
  if gate == nil then
    log("not claiming: cannot check pause or budget: " .. tostring(err))
    return false, "error"
  end
  if gate.allow then
    if announced_pause ~= nil then
      if announced_pause:sub(1, 5) == "halt|" then
        log("halt cleared; claiming resumed")
      else
        log("pause cleared; claiming resumed")
      end
      announced_pause = nil
    end
    if announced_quota ~= nil then
      log("quota gates open; claiming resumed")
      announced_quota = nil
    end
    if gate.base_error and gate.base_error ~= "" then
      log("cannot read the default branch's checks, claiming anyway: " .. tostring(gate.base_error))
    elseif announced_base ~= nil then
      log("default branch is no longer red; claiming resumed")
      announced_base = nil
    end
    return true, nil
  end
  local why = tostring(gate.reason or gate.stopped_by or "blocked")
  if gate.stopped_by == "halted" then
    local hkey = "halt|" .. ((gate.halted and (tostring(gate.halted.since or "") .. "|" .. tostring(gate.halted.reason or ""))) or why)
    if announced_pause ~= hkey then
      log("not claiming: " .. why .. " (no lane is woken; lanes untouched)")
      announced_pause = hkey
    end
  elseif gate.stopped_by == "paused" then
    local pkey = (gate.paused and (tostring(gate.paused.since or "") .. "|" .. tostring(gate.paused.reason or ""))) or why
    if announced_pause ~= pkey then
      log("not claiming: " .. why .. " (running lanes go on)")
      announced_pause = pkey
    end
  elseif gate.stopped_by == "base_red" then
    -- Keyed by the commit: a check that fails later on the same one is not news.
    announced_pause = nil
    local bkey = (gate.base and gate.base.sha) or why
    if announced_base ~= bkey then
      log("not claiming: " .. why .. " (running lanes go on)")
      announced_base = bkey
    end
  elseif gate.stopped_by == "quota" then
    announced_pause = nil
    announced_claim_quota = nil
    local qkey = quota_key(gate)
    if announced_quota ~= qkey then
      log("not claiming: " .. why)
      announced_quota = qkey
    end
  elseif announced_stop ~= gate.stopped_by then
    log("not claiming: " .. why .. "; claiming nothing more in this run (running lanes go on)")
    announced_stop = gate.stopped_by
  end
  return false, gate.stopped_by
end

-- adapter_loads runs `hyp adapter check` on the main checkout, which `hyp fetch --ff` has just
-- brought up to date. An adapter merged for a newer hyp than this one (an unknown key) fails
-- every `hyp` call the foreman and the lanes make, so nothing is claimed until hyp is rebuilt:
-- it logs the reason once and returns false; running lanes go on. The check answers exit 1, with
-- the reasons on standard output, for an adapter it cannot read; any other failure (no adapter
-- found, no answer) is not skew, and the claim goes ahead as before. The next claim attempt after a rebuild resumes by itself.
local function adapter_loads()
  local r, err = run({ hyp, "adapter", "check", "-C", project }, { timeout = 90 })
  if r == nil then
    log("adapter check did not answer, claiming anyway: " .. tostring(err))
    return true
  end
  local why = trim(r.stdout)
  if r.ok or tonumber(r.code) ~= 1 or why == "" then
    if announced_skew ~= nil then
      log("adapter loads again; claiming resumed")
      announced_skew = nil
    end
    return true
  end
  why = why:gsub("%s*\n%s*", "; ")
  if announced_skew ~= why then
    log("not claiming: the adapter on main is newer than this hyp, rebuild it (" .. why .. "); running lanes go on")
    announced_skew = why
  end
  return false
end

-- fetch_base runs `hyp fetch --ff` so `project.base` and the main checkout's default branch
-- are current before a claim (the main checkout holds the adapter that governs every lane).
-- A transient fetch failure is logged and the claim goes ahead from what the checkout has.
-- When `--ff` refuses the checkout (exit 3: dirty, on another branch, detached HEAD, diverged
-- or mid-operation), it never resets or stashes: it logs why and returns false so nothing is
-- claimed until a person fixes the main checkout. The time limit is over fetch's own 5 minutes.
local FETCH_TIMEOUT = 330

local function fetch_base()
  if dry then
    log("  would run: " .. hyp .. " fetch --ff (a dry run of the foreman fetches nothing)")
    return true
  end
  local r, err = run({ hyp, "fetch", "--ff", "-C", project }, { timeout = FETCH_TIMEOUT })
  if r == nil then
    log("fetch failed, claiming from the checkout as it is: " .. tostring(err))
    return true
  end
  if r.ok then
    if announced_ff ~= nil then
      log("main checkout ready; claiming resumed")
      announced_ff = nil
    end
    return adapter_loads()
  end
  local msg = trim(r.stderr)
  if msg == "" then
    msg = hyp .. " fetch --ff exited " .. tostring(r.code)
  end
  msg = msg:gsub("\n", " ")
  if tonumber(r.code) == 3 then
    if announced_ff ~= msg then
      log("not claiming: " .. msg .. " (running lanes go on)")
      announced_ff = msg
    end
    return false
  end
  log("fetch failed, claiming from the checkout as it is: " .. msg)
  return true
end

-- WAITS_ON turns a reason `hyp claim` passed an item over (internal/lane/pick.go and
-- cmd/gh-hyperion) into what the item waits on. Each pattern is matched after the "): " that
-- closes the item's title, since a title may itself hold parentheses and colons.
local WAITS_ON = {
  { "it depends on (%S+) %(", "waits on %s" },
  { "its paths overlap lane (%S+)", "waits on lane %s (paths overlap)" },
  { "it predicts no paths, so it may overlap lane (%S+)", "waits on lane %s (no predicted paths)" },
  { "that lane predicts no paths, so it may overlap lane (%S+)", "waits on lane %s (no predicted paths)" },
  { "it conflicts with lane (%S+)", "waits on lane %s (conflict)" },
  { "already in lane (%S+)", "is already in lane %s" },
  { "open ruling: ", "waits on a ruling" },
  { "human%-gated by (%b\"\")", "waits on an attended claim (gate %s)" },
  { "Ready contract missing: (.*)$", "waits on its Ready contract (%s)" },
  { "hyperion block: ", "waits on a fix to its hyperion block" },
  { "the body has %d+ hyperion blocks", "waits on a fix to its hyperion block" },
  { "it was split into parts", "waits on its parts" },
  { "Size (%a+) is over", "waits on a split (Size %s)" },
  { "claimed on another host %(host ([^,%)]+)", "is claimed on host %s" },
  { "author .- is not trusted", "waits on a trusted author" },
  { "author is unknown", "waits on a trusted author" },
}

-- short_nothing puts `hyp claim`'s "nothing to claim" answer in one short line: that no item
-- is Ready, or how many were passed over and what each waits on. It drops everything before
-- the answer (rex's "Error:", the claim lock notice). nil when it cannot read the answer.
local function short_nothing(output)
  if output:find("nothing to claim: no item is Ready", 1, true) then
    return "no item is Ready"
  end
  local _, stop = output:find("nothing to claim; every Ready item was passed over:", 1, true)
  if not stop then
    return nil
  end
  local items = {}
  for line in output:sub(stop + 1):gmatch("[^\n]+") do
    local id = line:match("^%s+(%S+) %(")
    if id then
      local first, waits = nil, nil
      for _, w in ipairs(WAITS_ON) do
        local at, _, what = line:find("%): " .. w[1])
        if at and (not first or at < first) then
          first, waits = at, string.format(w[2], what)
        end
      end
      -- A reason this list does not know is given as hyp wrote it.
      waits = waits or line:match("^%s+%S+ %b(): (.*)$") or "was passed over"
      items[#items + 1] = id .. " " .. trim(waits)
    end
  end
  if #items == 0 then
    return nil
  end
  return #items .. " Ready item" .. (#items == 1 and "" or "s") .. " passed over: " .. table.concat(items, "; ")
end

-- claim_one checks pause and budget, fetches and fast-forwards the base, then runs lane.lua
-- (`hyp claim` and pane open). Never kills a running lane. It returns "claimed", "none" (the
-- answer was "nothing to claim": no item Ready, or every one passed over), "error" (the claim
-- failed for any other reason: an adapter or board error; it is logged and the next tick tries
-- again, with no idle backoff), "wait" (a gate, the claim lock or the main checkout holds it;
-- try again next tick) or "stop" (the run's budget is spent).
local function claim_one()
  local allowed, stopped_by = check_claim_gate()
  if not allowed then
    -- While paused or halted, keep want_claim so the next tick claims after it is cleared.
    -- Past a per-run budget, this run claims nothing more.
    if stopped_by == "max_claims" or stopped_by == "until" then
      want_claim = false
      return "stop"
    end
    return "wait"
  end
  if not fetch_base() then
    -- Keep want_claim so the next tick tries again once a person fixes the main checkout, or
    -- rebuilds hyp when main's adapter is newer than it.
    return "wait"
  end
  local argv = { "rex", "do", lane_script, "project=" .. project, "hyp=" .. hyp, "--json" }
  if model ~= "" then
    argv[#argv + 1] = "model=" .. model
  end
  if effort ~= "" then
    argv[#argv + 1] = "effort=" .. effort
  end
  if attended then
    argv[#argv + 1] = "attended=true"
  end
  if max_lanes then
    argv[#argv + 1] = "max_lanes=" .. tostring(max_lanes)
  end
  if dry then
    log("  would claim the next item: " .. table.concat(argv, " "))
    want_claim = false
    return "none"
  end
  local r, err = run(argv, { timeout = 300 })
  if r == nil then
    -- Keep the claim armed: a failure to run it says nothing about the board.
    want_claim = true
    announced_claim_quota = nil
    log("claim failed: " .. tostring(err))
    return "error"
  elseif not r.ok then
    local msg = trim(r.stderr .. " " .. r.stdout):gsub("\n", " ")
    if msg:find("another claim or plan is running", 1, true) then
      -- Keep want_claim so the next tick tries again once the lock clears.
      log("not claiming yet: " .. msg)
      return "wait"
    elseif msg:find("(weekly pace)", 1, true) or msg:find("(window reserve)", 1, true) or msg:find("(parked)", 1, true) or msg:find("(large quota threshold)", 1, true) then
      -- Keep want_claim so the next tick tries again once the quota gate opens.
      local qkey = msg:match("pool%s+%S+:%s+%S+%s+%([^)]+%)") or msg
      if announced_claim_quota ~= qkey then
        log("not claiming: " .. msg)
        announced_claim_quota = qkey
      end
      return "wait"
    elseif msg:find("nothing to claim", 1, true) then
      want_claim = false
      announced_claim_quota = nil
      -- Nothing Ready, or every Ready item passed over, is a normal answer.
      log("nothing claimed: " .. (short_nothing(r.stderr .. "\n" .. r.stdout) or msg))
      return "none"
    else
      -- Any other failure (an adapter or board error, a bad flag) is not an answer about the
      -- board: keep the claim armed so the next tick tries again, and log it as a failure.
      want_claim = true
      announced_claim_quota = nil
      log("claim failed: " .. msg)
      return "error"
    end
  else
    want_claim = false
    if announced_claim_quota ~= nil then
      log("quota gates open; claiming resumed")
      announced_claim_quota = nil
    end
    claims = claims + 1
    local count = max_claims and (" (" .. claims .. " of " .. max_claims .. " claims used)") or ""
    log("claimed: " .. trim(r.stdout):gsub("%s+", " ") .. count)
    if max_claims and claims >= max_claims and announced_stop ~= "max_claims" then
      log("claim budget reached (" .. claims .. " of " .. max_claims .. " claims used); claiming nothing more in this run (running lanes go on)")
      announced_stop = "max_claims"
    end
    return "claimed"
  end
end

-- claim_free_slots fills free lane slots, one claim at a time. Before each claim it asks Go
-- (`hyp foreman can-claim --running`) whether to try: a slot must be free, and after a claim
-- that found nothing claimable, only a start or a close (want_claim), a change of Ready, or the
-- idle backoff opens it again. The gates are still checked inside claim_one.
local CLAIM_LOOP_MAX = 32
local function claim_free_slots(running)
  if announced_stop == "max_claims" or announced_stop == "until" then
    return
  end
  for _ = 1, CLAIM_LOOP_MAX do
    local hargs = can_claim_args(false, running)
    if want_claim then
      hargs[#hargs + 1] = "--armed"
    end
    if idle_since ~= "" then
      hargs[#hargs + 1] = "--idle-since"
      hargs[#hargs + 1] = idle_since
      hargs[#hargs + 1] = "--idle-ready"
      hargs[#hargs + 1] = idle_ready
    end
    local d, err = hyp_json(hargs, { timeout = 30 })
    if d == nil then
      log("not claiming: cannot check the lane slots: " .. tostring(err))
      return
    end
    local try = d.try_claim
    if try == nil then
      -- An older hyp has no try_claim: claim only when a start or a close asked, as before.
      try = want_claim
    end
    if not try then
      if d.try_claim ~= nil and (tonumber(d.free_slots) or 0) <= 0 then
        want_claim = false
      end
      return
    end
    local res = claim_one()
    if res == "claimed" then
      idle_since, idle_ready = "", ""
      running = running + 1
    elseif res == "none" then
      idle_since = os.date("!%Y-%m-%dT%H:%M:%SZ")
      idle_ready = tostring(d.ready_key or "")
      return
    else
      return
    end
  end
end

-- Background `hyp plan` state. A plan runs as its own bounded process (`rex.exec.start`) off
-- the tick's critical path, so watching lanes and reacting to exits never wait on it. It
-- decides nothing here: whether the queue changed, and whether a claim or another plan is
-- running, are `hyp plan`'s to say (under the claim lock). The foreman starts at most one
-- plan at a time, holds claims while one is running, and logs when it is running or finished.
-- The time limit is over the planner's own 3 minutes plus the board writes.
local PLAN_TIMEOUT = 480
local plan_proc = nil
local plan_running_logged = false
local plan_wait_claim_logged = false

local function reap_plan()
  local proc = plan_proc
  local was_logged = plan_running_logged
  plan_proc = nil
  plan_running_logged = false
  plan_wait_claim_logged = false
  if proc == nil then
    return
  end
  local r, err = proc:wait()
  if r == nil then
    log("plan failed: " .. tostring(err))
    return
  end
  if r.timed_out then
    log("plan failed: timed out after " .. tostring(PLAN_TIMEOUT) .. "s")
    return
  end
  local v = decode(r.stdout)
  if v == nil then
    local msg = trim(r.stderr)
    if msg == "" then
      msg = hyp .. " plan exited " .. tostring(r.code)
    end
    log("plan failed: " .. msg:gsub("\n", " "))
    return
  end
  if v.up_to_date then
    if was_logged then
      log("plan finished: up to date")
    end
    return -- this queue was planned and the plan carried out: nothing to do, nothing to say
  end
  log("plan finished: " .. tostring(v.source) .. (v.called and ", one call" or ", no call") ..
    ((v.reason and v.reason ~= "") and (", " .. v.reason) or "") .. "; " .. #(v.acts or {}) .. " writes, " ..
    tostring(v.failed or 0) .. " failed")
end

-- poll_plan checks any background `hyp plan` process without waiting: returns true while it
-- is still running (logging once), or reaps and logs it once it has exited.
local function poll_plan()
  if plan_proc == nil then
    return false
  end
  if plan_proc:running() then
    if not plan_running_logged then
      log("plan: running (pid " .. tostring(plan_proc.pid) .. ")")
      plan_running_logged = true
    end
    return true
  end
  reap_plan()
  return false
end

-- start_plan starts `hyp plan` as its own bounded background process if none is running.
local function start_plan()
  if dry then
    log("  would run: " .. hyp .. " plan (a dry run of the foreman asks no planner)")
    return
  end
  if plan_proc ~= nil then
    return
  end
  local p, err = rex.exec.start({ hyp, "plan", "-C", project, "--json" }, { cwd = project, timeout = PLAN_TIMEOUT })
  if p == nil then
    log("plan failed: cannot run " .. hyp .. ": " .. tostring(err))
    return
  end
  plan_proc = p
  plan_running_logged = false
  plan_wait_claim_logged = false
end

-- ---- one tick ----

local busy = false

-- hyp tick may say "look at this lane again in N seconds" (recheck_seconds): a hookless
-- lane's pane is at its idle prompt but has not yet been still long enough to count as a turn
-- end, and a whole interval is too long to wait. This script only schedules the look; whether
-- the turn has ended is still decided by `hyp tick`. One look per lane is pending at a time.
local rechecks = {}
local recheck_lane

-- tick_lane looks at one lane this host runs: it captures the pane, asks `hyp tick` and carries
-- out the ops. `map` is the panes by label. A lane whose push runs is left alone: no second
-- act is planned for it. follow_up is the look right after a push, which starts no other.
local function tick_lane(row, map, follow_up)
  if pushes[row.item] then
    return
  end
  push_waiting[row.item] = nil -- set again if this look plans a push and finds no slot
  local block = map["hyp:" .. row.item]
  local state = pane_state(block)
  local screen = ""
  if state == "alive" or state == "exited" then
    screen = capture(block)
  end
  local targs = { "tick", "-C", project, "--pane", state, "--screen", "-", "--claims", tostring(claims) }
  if max_claims then
    targs[#targs + 1] = "--max-claims"
    targs[#targs + 1] = tostring(max_claims)
  end
  if budget_until ~= "" then
    targs[#targs + 1] = "--until"
    targs[#targs + 1] = budget_until
  end
  targs[#targs + 1] = row.item
  local function run_tick()
    local step, terr = hyp_json(targs, { stdin = screen, timeout = 180 })
    if step == nil then
      log(row.item, "tick failed: " .. tostring(terr))
      return nil, false
    end
    if step.action ~= "none" then
      log(row.item, row.ref or "", step.action, step.kind or "", "-", step.reason or "")
    end
    local ctx = { block = (state ~= "missing") and block or nil, screen = screen, item = row.item, row = row, follow_up = follow_up }
    local good, why = run_ops(step, ctx)
    if not good then
      log(row.item, "stopped: " .. tostring(why))
      return step, false
    end
    return step, true
  end
  local step, good = run_tick()
  if good and step and step.action == "push" and not dry then
    return -- the push runs in the background, or waits for a slot
  end
  if good and step then
    if step.action == "close" then
      closed_now = closed_now + 1
    end
    if step.claim_next or step.claim_blocked == "paused" or step.claim_blocked == "halted" or step.claim_blocked == "quota" then
      want_claim = true
    elseif step.claim_blocked and step.claim_blocked ~= "" then
      if announced_stop ~= step.claim_blocked then
        log("not claiming: " .. tostring(step.no_claim_reason or step.claim_blocked) .. "; claiming nothing more in this run (running lanes go on)")
        announced_stop = step.claim_blocked
      end
      want_claim = false
    end
    local secs = tonumber(step.recheck_seconds) or 0
    if secs > 0 and step.action == "none" and not once and not rechecks[row.item] then
      -- A second past the time `hyp tick` named, so the look is never a moment early.
      rechecks[row.item] = true
      rex.after(secs + 1, function()
        rechecks[row.item] = nil
        recheck_lane(row, 1)
      end)
    end
  end
end

-- after_pushes looks, without waiting for the interval, at the lanes whose push has just
-- succeeded (right after `hyp push` opens a pull request, so auto-merge is armed when
-- merge.auto is set), and then, as pushes have ended and slots are free, at the lanes whose
-- push waited for one.
local function after_pushes(done)
  local waiting = {}
  for _, row in pairs(push_waiting) do
    waiting[#waiting + 1] = row
  end
  table.sort(waiting, function(a, b) return a.item < b.item end)
  if #done == 0 and #waiting == 0 then
    return
  end
  local map, perr = panes()
  if map == nil then
    log(perr)
    return
  end
  for _, row in ipairs(done) do
    tick_lane(row, map, true)
  end
  for _, row in ipairs(waiting) do
    tick_lane(row, map)
  end
end

-- arm_push_poll has the pushes looked at again shortly, while any runs.
local poll_pushes
local function arm_push_poll()
  if once or poll_pending or push_count == 0 then
    return
  end
  poll_pending = true
  rex.after(PUSH_POLL, poll_pushes)
end

poll_pushes = function()
  poll_pending = false
  -- A running tick reaps them itself, and arms the poll again when it ends.
  if busy then
    return
  end
  busy = true
  local ok, err = pcall(function()
    local done, ended = reap_pushes()
    if ended > 0 then
      after_pushes(done)
    end
  end)
  busy = false
  if not ok then
    log("push error: " .. tostring(err))
  end
  arm_push_poll()
end

-- drain_pushes waits for every push, the waiting ones included: stopping the script would stop
-- them (once=true).
local function drain_pushes()
  while push_count > 0 do
    local row, good = reap_push(running_pushes()[1])
    after_pushes(good and { row } or {})
  end
end

-- recheck_lane looks at one lane again, outside the interval. The next interval is never
-- moved. A tick that is running when the time comes gets one retry a little later: past that
-- the lane waits for the next interval, as it did before.
recheck_lane = function(row, retries)
  if busy then
    if (retries or 0) > 0 then
      rex.after(2, function() recheck_lane(row, retries - 1) end)
    end
    return
  end
  busy = true
  local ok, err = pcall(function()
    local map, perr = panes()
    if map == nil then
      log(perr)
      return
    end
    tick_lane(row, map)
  end)
  busy = false
  if not ok then
    log("recheck error: " .. tostring(err))
  end
  arm_push_poll()
end

local function tick()
  if busy then
    log("a tick is still running; skipping this one")
    return
  end
  busy = true
  closed_now = 0
  local ok, err = pcall(function()
    reap_pushes() -- a finished push frees its slot, and the loop below looks at its lane
    local rows, serr = hyp_json(status_args())
    if rows == nil then
      log("status failed: " .. tostring(serr))
      return
    end
    local map, perr = panes()
    if map == nil then
      log(perr)
      return
    end
    push_waiting = {} -- the loop notes again which lanes still wait
    for _, row in ipairs(rows) do
      if row.host == "local" then
        tick_lane(row, map)
      end
    end
    local plan_running = false
    if plan_queue then
      plan_running = poll_plan()
    end
    if claim_next then
      local armed = want_claim
      if plan_running then
        if armed and not plan_wait_claim_logged then
          log("not claiming yet: waiting for running plan to finish")
          plan_wait_claim_logged = true
        end
      else
        -- The lanes this tick closed have left their slots already.
        claim_free_slots(#rows - closed_now)
      end
      if not armed and budget_until ~= "" and announced_stop == nil then
        check_claim_gate()
      end
    end
    if plan_queue and not plan_running then
      start_plan()
    end
  end)
  busy = false
  if not ok then
    log("tick error: " .. tostring(err))
  end
  arm_push_poll()
end

-- ---- start ----

-- A lane's harness exiting is news: look at once instead of at the next interval.
local started = false
local selftest = { block = nil, seen = false }
local pending = false

rex.on("terminal.child_exited", function(ev)
  if selftest.block and ev and ev.block_id == selftest.block then
    selftest.seen = true
    return
  end
  if started and not pending and not once then
    pending = true
    rex.after(3, function()
      pending = false
      tick()
    end)
  end
end)

local window = rex.session.new_window{
  layout = rex.layout.block{
    flavor = TERMINAL,
    label = "hyp:selftest",
    options = { command = { "true" }, exit = { on_completion = false } },
  },
  window_label = "hyp-selftest",
  focus = false,
}
if window == nil then
  die("cannot open the throwaway pane that tests the exit event")
end
selftest.block = window.block_ids and window.block_ids[1]

local waited = 0
local probe
probe = rex.every(0.5, function()
  waited = waited + 0.5
  if not selftest.seen and waited < 15 then
    return
  end
  probe:cancel()
  rex.session.close_window{ window_id = window.window_id }
  if not selftest.seen then
    die("the terminal.child_exited event never arrived: the foreman cannot tell when a harness exits, so it will not run")
  end
  local rows, serr = hyp_json(status_args())
  if rows == nil then
    die("cannot read the lanes: " .. tostring(serr))
  end
  local mine = 0
  for _, r in ipairs(rows) do
    if r.host == "local" then
      mine = mine + 1
    end
  end
  local gate, gerr = hyp_json(can_claim_args(true, #rows), { timeout = 30 })
  if gate == nil then
    die("cannot check pause or budget: " .. tostring(gerr))
  end
  if gate["until"] and gate["until"] ~= "" then
    budget_until = gate["until"]
  end
  local extra = ""
  if max_lanes then
    extra = extra .. ", max " .. max_lanes .. " lanes"
  end
  if max_claims then
    extra = extra .. ", max " .. max_claims .. " claims"
  end
  if budget_until ~= "" then
    extra = extra .. ", until " .. budget_until .. " UTC"
    if gate.until_local and gate.until_local ~= "" then
      extra = extra .. " (" .. gate.until_local .. " host zone)"
    end
  end
  if not gate.allow then
    extra = extra .. ", " .. tostring(gate.reason or gate.stopped_by)
    if gate.stopped_by == "halted" then
      announced_pause = "halt|" .. ((gate.halted and (tostring(gate.halted.since or "") .. "|" .. tostring(gate.halted.reason or ""))) or tostring(gate.reason or "halted"))
    elseif gate.stopped_by == "paused" then
      announced_pause = (gate.paused and (tostring(gate.paused.since or "") .. "|" .. tostring(gate.paused.reason or ""))) or tostring(gate.reason or "paused")
    elseif gate.stopped_by ~= "quota" then
      announced_stop = gate.stopped_by
    end
  end
  if claim_next and gate.claim_on_start then
    want_claim = true
  end
  log("started: " .. #rows .. " lanes on the board, " .. mine .. " claimed on this host; interval " .. interval .. "s" ..
    (dry and ", dry run" or "") .. (claim_next and "" or ", not claiming") .. extra)
  started = true
  tick()
  if once then
    drain_pushes()
    if plan_proc ~= nil then
      reap_plan()
    end
    rex.stop(0)
    return
  end
  rex.every(interval, tick)
end)
