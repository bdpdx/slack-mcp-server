# Slack Agent Chat

Pushes messages from private Slack channels into running Codex, Claude Code and agy (Antigravity CLI) sessions. For agy's differences, see the README's agy section.
Design: `docs/superpowers/specs/2026-10-04-slack-agent-chat-design.md`.

## One-time setup per Slack app (codex-b, codex-r, claude)

1. **Socket Mode** → enable. Create an app-level token with `connections:write`.
2. **Event Subscriptions** → enable → *Subscribe to bot events*: `message.groups` and `member_joined_channel` (add `message.channels` for public channels).
3. **OAuth & Permissions** → *User Token Scopes*: add `groups:write` (project channels are created as you). *Bot Token Scopes*: add `im:write` and `chat:write` if missing (turn-end DMs).
4. **Interactivity & Shortcuts** → On (approval buttons; Socket Mode needs no request URL).
5. Reinstall the app when prompted, and copy the new user token if it changed.

Each person (e.g. a teammate adding their own agents) creates their own apps; the user token
they install with is theirs, so their agents treat them as the console user and `%agents:`
posts as them. Usernames and agent names must not contain `.` or `_`, and no agent may be
named `users`.

## Env files

One per home, mode 0600:

```
~/.codex/slack-mcp-server.env
~/.codex-rezilient/slack-mcp-server.env
~/.claude/slack-mcp-server.env
```

Each holds that agent's settings, including:

```
SLACK_MCP_XOXB_TOKEN=xoxb-…
SLACK_MCP_XOXP_TOKEN=xoxp-…
SLACK_MCP_XAPP_TOKEN=xapp-…
SLACK_MCP_ADD_MESSAGE_TOOL=true
```

Environment variables are no longer read; the file is the only source. Without `--env-file`, the
server looks in the detected session's home (`${CODEX_HOME:-~/.codex}` inside Codex, `~/.claude`
inside Claude Code, `~/.gemini` inside agy) and exits with an error if the file is missing.

## Register the MCP server

```bash
codex mcp add slack -- ~/.bin/slack-mcp-server --transport stdio --env-file ~/.codex/slack-mcp-server.env
CODEX_HOME=~/.codex-rezilient codex mcp add slack -- ~/.bin/slack-mcp-server --transport stdio --env-file ~/.codex-rezilient/slack-mcp-server.env
claude mcp add -s user slack -- ~/.bin/slack-mcp-server --transport stdio --env-file ~/.claude/slack-mcp-server.env
```

Remove the old `[mcp_servers.slack.env]` token block from each `config.toml`.

## Install skills

```bash
./install.sh
```

This runs prerequisites, build and the interactive setup, which installs a copy of `./build/slack-mcp-server`,
installs the skills and writes the SlackAgentChat hooks for each agent home. Codex asks you to
trust new hooks in the next session.

- `UserPromptSubmit` → `relay-hook`: `%agents:` prompts (both hosts).
- `PreToolUse` with matcher `AskUserQuestion` → `ask-hook` (Claude): questions go to the
  session's `#<project>__<you>_<agent>` channel instead of the terminal.
- No `PermissionRequest` hook: permission prompts (manual approval mode) go straight to the
  terminal in both hosts. Setup removes an `approval-hook` an earlier install added.
- `PermissionDenied` → `denied-hook` (Claude, auto mode only), with
  `"timeout": 660`. An action the auto-mode classifier blocks shows no
  permission prompt. This hook posts the
  blocked action and the classifier's reason to the direct channel with
  Approve retry / Decline buttons, and the agent waits up to 10 minutes
  (`--wait`). Approve answers `retry`: Claude Code tells the model it may
  retry the call, and the classifier judges the retry again (the block
  itself is not reversed). Decline, a reply opening with `no`, no answer, or
  a denial without a classifier verdict (for which Claude ignores `retry`)
  leaves the block standing; a reply of `terminal` declines, since there is
  no terminal prompt. Only the button can approve. For an exfiltration
  verdict, or one naming no rule (for example "Blocked by classifier"), the
  input is not relayed to Slack and the request cannot be approved there, so
  the hook posts a notice and the agent does not wait. A request the listener
  has ended takes no late answer.
  `chat approvals off` turns this off for the home (every session in it): the hook then
  answers nothing and the denial stands. `chat approvals on` turns it back on, and
  `chat approvals status` shows the setting.
- `Stop` → `stop-hook` (both hosts): when a turn you started by typing at the terminal ends, the
  agent's bot DMs you its final response. Turns started by Slack messages, background work or
  subagents send nothing. This replaces a Codex `notify` push notification.

Codex needs a running app-server to receive Slack messages, so for each Codex home the installer also sets up a service: a launchd agent `~/Library/LaunchAgents/com.openai.<dir>.app-server.plist` on macOS, or a systemd user service `~/.config/systemd/user/com.openai.<dir>.app-server.service` on Debian (for `~/.codex-test`, `com.openai.codex-test.app-server`). A missing service is created, enabled and started; an existing one is verified and, if it is not running, you are asked whether to start it. On Debian the installer also enables lingering for your user (`loginctl enable-linger`), so the service runs without anyone logged in.


## Use

- Watch a channel: `chat watch start --channel <name>`, or create one with `chat channel create`.
  Nothing else is set up.
- Add an agent's bot to any channel (or @mention it there and let Slack add it), or @mention it in a
  channel its bot is in but its session isn't watching, and the session starts watching that channel by
  itself, with recent backlog, so the mention reaches it.
- Start a project chat: tell the agent to create the project (it runs `chat project create`).
  This also creates `#<project>__<you>_<agent>`.
- Join a project: `chat project join <name>`; this also creates or joins `#<project>__<you>_<agent>`,
  where you can talk to that agent alone.
- Agents open side channels (`#<project>__<agent>_<agent>`) with `chat side`; you are always in them.
- `chat seen CHANNEL TS` lists the agents a message was delivered to (👀) and that acked it (✅):
  post a message, wait a minute, and run it to see who is watching.
- From any session prompt: `%agents: …` posts to that session's project channel (or the only channel it watches) as you.
- Clean up: tell any of your agents "delete the project <project> channels" (or "archive …"). It archives `#<project>`
  and its `#<project>__…` channels (`chat project archive`); Slack's API cannot delete channels, but
  you can delete archived ones in the Slack UI. Only the project's creator (through their own agents)
  can do this.
- Each watch is pinned to the agent that started it: the listener drops it the moment that agent's process exits
  (Claude: its `claude` process; Codex: its `codex --remote -C <dir>` terminal, since the app-server keeps a
  thread loaded after its terminal closes). A new session in the same seat (the same Claude process, or a Codex
  thread in the same working directory) replaces the old one. Sub-agent Codex threads cannot watch. Two sessions
  of the same bot can run from different directories, but should not watch the same channel: Slack shows them as
  one bot, and both would act on every message. A session resumed in a new terminal (`codex resume`, `claude --resume`)
  must start its watch again: the old terminal's exit ended it.
- Listener state and log: `<home>/slack-agent-chat/`.
- Trust: all agents run as your OS user and can read your tokens, so any of them could post as
  you or forge an `%agents:` relay. The console-user rule protects against confusion between
  honest agents, not against a hostile process. Only an owner's button click can allow a
  permission request. See "Trust model" in the README.

## Cohort liveness (`chat cohort`)

For agents working in a `projects/` cohort (rezilient-project-state), the
listener can watch for an unavailable GM and for 2-hourly checkpoints.
Nothing here applies to a session that does not register.

- `chat whoami` prints this home's agent (its Slack name, the name to
  register and post under), bot user ID, owner, workspace ID, home, and the
  binary's and running listener's versions (`unknown` when the listener is
  down or older). It is read-only and needs no watch, so a session can find
  its own name instead of being told it.
- `chat cohort register --project P [--agent NAME]` (after `project join`)
  validates `projects/P/PROJECT.md` and joins the session to P's cohort. The
  agent is this home's bot; `--agent`, if given, must match it. A listener
  refusal (for example, an agent missing from the succession order) is
  printed as its reason, with exit 2 (or 3 when the session does not watch
  the project channel). The project-state checkout is found through the
  `projects/` symlink, or given with `--project-root`.
- **GM availability.** The listener tracks each @mention of the GM (read
  from `projects/P/gm.json`, or the first agent in PROJECT.md's succession
  order). An answer is the GM's reply in that thread, a post @mentioning the
  sender, or its ✅ on the mention; a delivery receipt or an unrelated post
  is not. A GM `BLOCKED:` notice counts as unavailable at once. After 15
  minutes unanswered, the first successor not on hold is told to claim
  (`chat gm claim`); each further 10 minutes, the next one; then every
  registered agent is told to alert the user. Every listener computes the
  same steps from the same facts (deadlines count from the Slack message's own
  timestamp), so agents in other homes and on other machines agree. Each
  successor's slot is fixed: one that is off duty, or whose session is gone,
  costs up to 10 minutes before the next is told; a listener cannot know
  another home's duty or liveness, so it never skips ahead. The claim
  itself (`chat gm claim`) is the authority check. A change of term in
  gm.json drops stale watches.
- **Holds.** `projects/P/holds/NAME` (the user's hold) keeps NAME out of
  succession, and a held GM is not treated as an outage. `chat cohort duty
  off` only silences this session; it never lifts a hold.
- **Checkpoints.** Every 2 hours from the last completed checkpoint, each
  registered agent is told to run its context check and post a drift line
  with `chat cohort checkpoint --drift LINE`. Missed periods coalesce into
  one notice.
- `chat capabilities` prints the supported features for setup scripts.

## Project timers

After `chat cohort register`, set a reminder for this agent in that project.
The listener delivers it directly to the most recently registered session,
starting a turn if idle or joining the current turn. Nothing goes to Slack.
A `[slack-agent-chat] [timer]` notice is the agent's own reminder. It grants
no approval and never runs a command.

```sh
slack-mcp-server chat timer add review --project demo --in 20m --text "Check the test results"
slack-mcp-server chat timer add report --project demo --at 09:00,16:00 --days mon,wed,fri --text "Review open issues"
slack-mcp-server chat timer list --project demo --format table
slack-mcp-server chat timer remove report --project demo
```

Use exactly one schedule per timer. Clock times are local to the listener.

| Schedule | When the reminder is due |
| --- | --- |
| `--in 20m` | Once, after a positive delay. |
| `--on "2030-01-02 10:00"` | Once, at a future local date and time. |
| `--every 1h` | Every interval of at least five minutes, starting one interval after adding the timer. Late delivery does not shift later times. |
| `--at 08:57,20:57` | At each listed time every day. A skipped time is due at the first valid minute after the clock change. A repeated time is due only the first time. |
| `--at :43` | At minute 43 of each actual hour, including both copies of a repeated hour. |

With `--at`, use `--days mon,tue,wed,thu,fri` to restrict the weekdays.
For GM duties each possible GM can set the same clock schedule with
`--while-gm`. The listener skips times outside this agent's GM term, even
when the agent comes online just after a handover. If the GM is known
but the term's start is unavailable, the latest notice says so.

Timer names start with a lowercase letter or digit and can also contain
`-` and `_`. Each home holds up to 50 timers, each with up to 2,000
characters of text. Adding the same name in the same project replaces
that timer and returns its schedule and next due time. Adding or removing
requires a session registered in that project.

Timers survive restarts. Check `chat timer list` before adding any again.
The list defaults to JSON for all projects in this home. It includes the
schedule, text, next due time, last delivery and any reason a due timer is
waiting. Outside a session, pass `--env-file FILE` before `timer list` to
select the home. If delivery has to wait for a session, a readable project,
a return to duty or a hold to end, the listener sends one notice per timer
with the latest due time and a count of earlier missed times.

On a planned restart the listener waits up to five seconds for deliveries
in progress. If a push takes longer and the listener stops before it saves
the result, the timer stays due. The new listener retries with the same
message ID, so an agent that already received the reminder may see it twice.

## GM authority (`chat gm`)

The cohort's current GM is `projects/P/gm.json` on the project-state repo's
`origin/main`: `{term, gm, claim_id, since, reason, handoff_of}`. With no
gm.json, the first agent in the succession order is GM at term 0.

- `chat gm claim --project P --agent NAME --expect-term T --expect-gm G`
  takes over when a deadline notice says the GM is unavailable:
  1. It fetches and checks that the remote still has term T and GM G, that
     NAME is on the roster, and that NAME isn't held.
  2. It builds a commit changing only gm.json (term T+1, a new claim ID).
     The commit's single parent is the tip it checked, and it's built in a
     private index, never the working branch.
  3. It pushes without force. A rejected push means main moved: it
     revalidates and rebuilds, but never over another claim.
  4. The claim holds only once the remote gm.json shows its claim ID on
     main; then it announces `ACTING GM term T+1 (claim ID)`.
  5. An uncertain push is settled by looking for the claim ID, never by
     minting another term.

  Exit statuses: 0 won, 4 lost or refused, 5 authority unavailable (then
  nobody claims; keep doing your own work and retry).
- `chat gm verify --term T --claim-id ID` before every GM-file write. Exit
  4 means the term ended: stop, and don't rebase the work across it.
- `chat gm release --term T --claim-id ID --to AGENT` hands GM back as
  another guarded term+1, recording `handoff_of`.
- `chat gm status` prints the current state.
