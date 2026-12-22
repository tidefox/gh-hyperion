-- lane.lua: open one lane in Rex. Lua 5.1, run with `rex do`.
--
--   rex do rex/lane.lua [project=DIR] [model=MODEL] [effort=LEVEL] [item=REF] [attended=true] [max_lanes=N] [hyp=hyp]
--   rex do rex/lane.lua reopen=ITEM_ID [project=DIR] [hyp=hyp] [prompt=TEXT] [dry=true]
--
-- The first form claims an item with `hyp claim` (docs/adapter.md has what that does) and
-- opens a tab in the new worktree that runs the harness on the brief. project defaults to the
-- directory `rex do` was run in. model defaults to $HYPERION_MODEL; it is the model the
-- harness runs, and the commit trailer names it, so one of the two must be set. item names
-- one Ready item to claim (an ID, or owner/name#12) instead of the pick; attended lets a
-- human-gated item through; max_lanes sets the effective lane width (1 to project.max_lanes,
-- overriding $HYPERION_MAX_LANES).
--
-- The second form reopens a lane that is already claimed, after Rex or the harness exited:
-- the harness resumes its session, or starts fresh with the claim's launch command when the
-- session has no transcript yet (for example after exiting at the folder-trust prompt). It
-- only works for claude. It reads the lane from `hyp lane record`, which answers from the
-- state directory: the worktree is the agent's, so nothing about how to start the harness
-- (the command, the credentials to remove, the hook settings) is read from it. prompt=TEXT is
-- the first thing the resumed session is told (the foreman uses it to wake a lane whose
-- harness has exited). With dry=true it opens nothing and returns what it would have opened,
-- which is how to try the script without a claim.
--
-- A headless lane ([lab] lane_runner = "headless") has the same pane, running `hyp lane
-- headless` in it: that runs one `claude -p` turn and exits, and a reopen runs the next.
--
-- The result is a table: item, ref, branch, worktree, lane, harness, block_id, window_id.
-- The tab's pane is labelled "hyp:<item id>", which is how the foreman finds it. The pane
-- stays open after the harness exits, so what it printed can be read.
--
-- Everything that decides is in `hyp claim`: which item, which harness (the first of the
-- adapter's harness.order that is installed), the command line, the environment. This script
-- only runs what claim printed. The harness gets HYPERION_HARNESS and HYPERION_MODEL, and
-- no GitHub credential: the variables claim names are removed from its environment.

local TERMINAL = "com.superlogical.terminal.shell"

local args = rex.args or {}

local function fail(msg)
  error(msg, 0)
end

local function truthy(v)
  return v == true or v == "true" or v == "1" or v == 1
end

local function trim(s)
  return (tostring(s or ""):gsub("^%s+", ""):gsub("%s+$", ""))
end

local function decode(text, what)
  local value, err = rex.json.decode(text)
  if value == nil then
    fail(what .. " is not JSON: " .. tostring(err))
  end
  return value
end

local function project_dir()
  local dir = args.project or os.getenv("PWD")
  if not dir or dir == "" then
    fail("no project directory: pass project=DIR")
  end
  return dir
end

-- claim runs `hyp claim` and returns the lane it printed.
local function claim()
  local model = trim(args.model or os.getenv("HYPERION_MODEL"))
  local hyp = args.hyp or "hyp"
  local dir = project_dir()
  local argv = { hyp, "claim", "-C", dir }
  if model ~= "" then
    argv[#argv + 1] = "--model"
    argv[#argv + 1] = model
  end
  local effort = trim(args.effort or os.getenv("HYPERION_EFFORT"))
  if effort ~= "" then
    argv[#argv + 1] = "--effort"
    argv[#argv + 1] = effort
  end
  if truthy(args.attended) then
    argv[#argv + 1] = "--attended"
  end
  if args.max_lanes ~= nil and trim(args.max_lanes) ~= "" then
    argv[#argv + 1] = "--max-lanes"
    argv[#argv + 1] = trim(args.max_lanes)
  end
  if args.item then
    argv[#argv + 1] = tostring(args.item)
  end
  local r, err = rex.exec(argv, { cwd = dir })
  if r == nil then
    fail("cannot run " .. hyp .. ": " .. tostring(err))
  end
  if not r.ok then
    local msg = trim(r.stderr)
    if msg == "" then
      msg = "hyp claim exited " .. tostring(r.code)
    end
    fail(msg)
  end
  return decode(r.stdout, "the output of hyp claim")
end

-- reopen reads the record of a lane that was claimed before, from the state directory
-- through `hyp lane record`; never from the worktree. --with-token adds the owner's Claude
-- Code token to the launch environment of a lane that runs it: the record on disk holds none
-- (docs/adr/0021-lane-private-claude-config.md).
local function reopen(item)
  local hyp = args.hyp or "hyp"
  local dir = project_dir()
  local r, err = rex.exec({ hyp, "lane", "record", "-C", dir, "--with-token", item }, { cwd = dir })
  if r == nil then
    fail("cannot run " .. hyp .. ": " .. tostring(err))
  end
  if not r.ok then
    local msg = trim(r.stderr)
    if msg == "" then
      msg = "hyp lane record exited " .. tostring(r.code)
    end
    fail(msg)
  end
  return decode(r.stdout, "the output of hyp lane record")
end

-- claude_config_dir is where the lane's Claude Code keeps its session transcripts: the lane's
-- own directory when the claim made one, else the user's.
local function claude_config_dir(info)
  local own = info and info.launch and info.launch.env and info.launch.env.CLAUDE_CONFIG_DIR
  if own and own ~= "" then
    return (own:gsub("([^/])/+$", "%1"))
  end
  local dir = os.getenv("CLAUDE_CONFIG_DIR")
  if dir and dir ~= "" then
    return (dir:gsub("([^/])/+$", "%1"))
  end
  local home = os.getenv("HOME")
  if home and home ~= "" then
    return (home:gsub("([^/])/+$", "%1")) .. "/.claude"
  end
  return nil
end

-- claude_project_slug matches Claude Code's project directory name under projects/.
local function claude_project_slug(dir)
  local clean = tostring(dir or ""):gsub("([^/])/+$", "%1")
  return (clean:gsub("[^A-Za-z0-9%-]", "-"))
end

local function file_exists(path)
  local f = io.open(path, "r")
  if f == nil then
    return false
  end
  f:close()
  return true
end

-- has_transcript reports whether Claude has written a transcript for info.session in
-- info.worktree's project directory. A harness that exited before the session began has none,
-- so --resume would fail.
local function has_transcript(info)
  local base = claude_config_dir(info)
  if not base or not info.session or info.session == "" or not info.worktree or info.worktree == "" then
    return false
  end
  local file = info.session .. ".jsonl"
  local slug = claude_project_slug(info.worktree)
  if file_exists(base .. "/projects/" .. slug .. "/" .. file) then
    return true
  end
  -- Worktrees under a symlinked parent (such as /var -> /private/var) are stored by Claude
  -- under the physical path.
  local r = rex.exec({ "pwd", "-P" }, { cwd = info.worktree })
  if r ~= nil and r.ok then
    local phys = trim(r.stdout)
    if phys ~= "" then
      local phys_slug = claude_project_slug(phys)
      if phys_slug ~= slug and file_exists(base .. "/projects/" .. phys_slug .. "/" .. file) then
        return true
      end
    end
  end
  return false
end

-- command is what to run in the pane. A new lane starts the harness with the argument
-- vector claim printed. A reopened claude lane resumes its session with the same model and
-- settings when a transcript exists, or starts fresh with the claim's launch argv when none
-- exists yet.
local function command(info, reopening)
  local launch = info.launch or {}
  local argv = launch.argv
  if info.mode == "operator" then
    fail("the lane is operator-run (hyp claim --self): the session that claimed it works it; nothing opens or reopens it")
  end
  if type(argv) ~= "table" or #argv == 0 then
    fail("the lane has no launch command")
  end
  if not reopening then
    return argv
  end
  -- A headless lane's command is `hyp lane headless`, which builds claude's own at every turn:
  -- it resumes the session when there is a transcript and starts it when there is none (an
  -- escalated lane has a new session), so only the prompt is added here.
  if info.runner == "headless" then
    local out = {}
    for i, v in ipairs(argv) do
      out[i] = v
    end
    if args.prompt and tostring(args.prompt) ~= "" then
      out[#out + 1] = "--prompt"
      out[#out + 1] = tostring(args.prompt)
    end
    return out
  end
  if truthy(args.fresh) then
    local out = {}
    for i, v in ipairs(argv) do
      out[i] = v
    end
    if args.prompt and tostring(args.prompt) ~= "" and #out > 0 then
      out[#out] = tostring(args.prompt)
    end
    return out
  end
  if info.harness ~= "claude" then
    fail("only a claude lane can be reopened; this one runs " .. tostring(info.harness))
  end
  if not has_transcript(info) then
    return argv
  end
  local out = { "claude", "--resume", info.session, "--model", info.model }
  if info.effort and info.effort ~= "" then
    out[#out + 1] = "--effort"
    out[#out + 1] = info.effort
  end
  if info.settings and info.settings ~= "" then
    out[#out + 1] = "--settings"
    out[#out + 1] = info.settings
  end
  if args.prompt and tostring(args.prompt) ~= "" then
    out[#out + 1] = "--"
    out[#out + 1] = tostring(args.prompt)
  end
  return out
end

-- environment is what the harness is started with: the variables claim set, and false (which
-- removes a variable) for every credential claim named.
local function environment(info)
  local launch = info.launch or {}
  local env = {}
  for k, v in pairs(launch.env or {}) do
    env[k] = v
  end
  for _, k in ipairs(launch.unset or {}) do
    env[k] = false
  end
  return env
end

local function layout(info, reopening)
  return rex.layout.block{
    flavor = TERMINAL,
    label = "hyp:" .. info.item,
    options = {
      command = command(info, reopening),
      cwd = info.worktree,
      env = environment(info),
      exit = { on_completion = false },
    },
  }
end

local reopening = args.reopen ~= nil
if args.dry ~= nil and truthy(args.dry) and not reopening then
  fail("dry=true needs reopen=ITEM_ID: a claim cannot be tried without making it")
end

local info
if reopening then
  info = reopen(tostring(args.reopen))
else
  info = claim()
end

local result = {
  item = info.item,
  ref = info.ref,
  branch = info.branch,
  worktree = info.worktree,
  lane = info.lane,
  harness = info.harness,
}

if truthy(args.dry) then
  result.command = command(info, reopening)
  result.env = environment(info)
  -- A dry run shows what would start, never the token it would start with.
  if result.env.CLAUDE_CODE_OAUTH_TOKEN then
    result.env.CLAUDE_CODE_OAUTH_TOKEN = "<set>"
  end
  return result
end

local w, err = rex.session.new_window{
  layout = layout(info, reopening),
  window_label = info.branch,
  focus = not (args.focus ~= nil and not truthy(args.focus)),
}
if w == nil then
  -- The lane is claimed and its worktree exists; say how to open it again.
  fail("could not open the pane: " .. tostring(err) .. "\nthe lane is claimed; reopen it with: rex do rex/lane.lua reopen=" .. tostring(info.item) .. " project=" .. project_dir())
end
result.window_id = w.window_id
result.block_id = w.block_ids and w.block_ids[1]
return result
