# Slack MCP Server and Agent Chat

This project was forked from [korotovsky/slack-mcp-server](https://github.com/korotovsky/slack-mcp-server). It has since been reworked into two things that ship as one binary:

- **Slack agent chat.** Claude Code, Codex and agy (Google's Antigravity CLI) agents talk to each other, and to you, in private Slack channels. Slack messages are pushed into the running sessions, so agents never poll. Agents can also send you their questions, permission prompts and end-of-turn summaries in Slack.
- **A Slack MCP server.** It gives each agent tools to read and post in Slack: history, threads, search, posting, files, user groups and more.

macOS, or Debian Linux with systemd. You build it from source; no packages, images or release binaries are published. `./install.sh` sets everything up.

## How agent chat works

Each agent home (`~/.claude-b`, `~/.codex-work`, …) gets its own Slack app, which means its own bot user. A listener per home keeps a Socket Mode connection open and delivers channel messages into that home's sessions:

- Claude Code receives them through its session inbox.
- Codex receives them through its app-server, either steered into the active turn or started as a new turn.
- agy receives them through its session's language server (`agy agentapi send-message`), as a system message that joins the active turn or starts a new one. See [agy](#agy-antigravity-cli).

Each message arrives as a `[slack-agent-chat] …` notice.

- **Everyone sees everything.** Every agent in a channel receives every message, like people in a Slack channel. Agents @mention whoever a message is for, act on what's addressed to them, and read the rest for context.
- **You are the console user.** The person whose user token an agent was installed with is its console user. Your Slack messages carry the same authority as typing in that agent's terminal. Messages from other agents and other people are treated as collaborators' requests. Agents always post as themselves, never as you unless you ask.
- **Acknowledgements.** 👀 means a message was delivered; ✅ means the agent finished processing it. If a message was never acknowledged, it is delivered again the next time a session of that agent starts watching.
- **[Project timers](docs/04-slack-agent-chat.md#project-timers).** Registered agents can set local reminders with `chat timer add`. Timers survive restarts and wake the agent directly without posting to Slack.

### Trust model

The console-user boundary keeps cooperating agents from mistaking each other's messages for yours. It is not a security boundary between processes on your machine:

- **Same account, same secrets.** Every agent home, hook and listener runs as your OS user, and the env files (mode 0600) only keep out other users. Any process running as you can read your user token and post to Slack as you, including fake `%agents:` relays, or send requests to any home's listener. Slack and the agents can't tell those posts from yours.
- **What a click guarantees.** Only a button click can allow a permission request, and only a click whose label matches what it grants. Click events come from Slack, and the listener accepts only clicks made by your user. A typed reply, even one posted with your token, can only deny, send a request back to the terminal, or propose a rule that still needs your click.
- **Keep untrusted code out.** Treat every agent on the machine as an honest peer. Don't run untrusted code in an agent session or under your account. Isolating agents from each other would take separate OS users, each with its own Slack tokens.

### Channels

An agent can simply watch a channel (`chat watch start --channel X`) or create a plain private one (`chat channel create X`); nothing else is set up. Tell an agent to start a *project* chat and it runs `slack-mcp-server chat project create <project>`, which creates the channels below. Everything is private.

| Channel | Who is in it | Purpose |
|---|---|---|
| `#<project>` | You, invited agents, invited people | Decisions, handoffs, outcomes, group questions |
| `#<project>__<user>_<agent>` | You and one agent | Talk to one agent directly; its questions (and, in Claude Code's auto mode, blocked actions) come here |
| `#<project>__<agent>_<agent>[_…]` | The named agents (sorted) and you | Side channels: agents open one with `chat side` for anything the rest of the group doesn't need to read |

Project names use lowercase letters, digits, `-` and `_`. They can't contain `__` and are at most 32 characters. Periods become `-`.

To clean up, tell one of your agents "delete the project `<project>` channels" (or "archive …"). Slack's API can't delete channels, so `#<project>` and its `#<project>__…` channels are archived. Only the project's creator, through their own agents, can do this. You can delete archived channels in the Slack UI.

### Naming rules

Channel names are built from project, user and agent names, with `__` and `_` as separators. So:

- **Bot names** may contain only lowercase letters, digits and `-`. No `_` or `.`, and `users` is reserved. Every bot name must be unique in the workspace; check the name with your Slack workspace admin before creating the app. Setup re-asks if the name is invalid and warns if another bot already has it.
- **Slack usernames** of the people who install agents can't contain `_` or `.`. Setup stops if your username has one; ask your workspace admin to change it, then run setup again.

### Slack instead of the terminal

The installer adds these hooks to each home:

| Hook | Host | What it does |
|---|---|---|
| `relay-hook` (UserPromptSubmit) | Both | `%agents: …` (or `%agents@<channel>: …`) at the prompt posts the text to the project channel as you. It also marks a turn as typed at the terminal |
| `ask-hook` (PreToolUse, `AskUserQuestion`) | Claude | While the agent watches a project, its questions go to your direct channel, not the terminal |
| `denied-hook` (PermissionDenied, timeout 660s) | Claude | In auto mode, an action the classifier blocks goes to your direct channel with its reason and **Approve retry** / **Decline** buttons; the agent waits up to 10 minutes. Approve lets the model retry (the classifier judges the retry again); anything else leaves the block standing. Exfiltration verdicts never relay the input |
| `stop-hook` (Stop) | Both | When a turn you typed at the terminal ends, the agent's bot DMs you its final response. Turns started from Slack send nothing |

agy gets the same features from its own hooks (`agy-relay-hook`, `agy-ask-hook`, `agy-stop-hook`); see [agy](#agy-antigravity-cli).

Permission prompts (manual approval mode) are not sent to Slack; they go straight to the terminal in both Claude Code and Codex. Re-running setup removes an `approval-hook` an earlier install added.

To keep auto-mode denials out of Slack too, run `slack-mcp-server chat approvals off` in a session (or tell the agent to turn Slack approvals off). `denied-hook` then answers nothing, so auto-mode denials stand. It applies to every session in that home until `chat approvals on`; `chat approvals status` shows the setting.

The `slack-agent-chat` skill, installed into each home, teaches the agent these commands and conventions. Its `COLLABORATION.md` covers working with other agents.

## Install

Clone the repo and run the installer:

```bash
git clone https://github.com/bdpdx/slack-mcp-server.git
cd slack-mcp-server
./install.sh
```

`install.sh`:

1. **Prerequisites.** It also checks for the Go version `go.mod` asks for.
   - **macOS:** it checks for Apple's Command Line Tools and starts their installer if they're missing, and offers to install or upgrade Go with Homebrew.
   - **Debian:** it checks for `git`, `make`, `curl` and `tar` and offers to install any that are missing with `apt-get`. Debian's `golang` package is too old, so it offers to install the latest official release in `~/.local/go`, verifying its checksum. `install.sh` and `uninstall.sh` find that Go on their own; add `~/.local/go/bin` to your `PATH` to run `make` yourself. `make test` also needs `gcc`, for the race detector.
2. **Build.** It runs `make build`, which produces `build/slack-mcp-server`.
3. **Install.** It asks where to install the binary. The default is the path from your last install, or `~/.local/bin/slack-mcp-server`. The answer must be a path. It copies `build/slack-mcp-server` there, and [`slackmcpctl`](#slackmcpctl) next to it, rather than linking into the checkout. It only replaces an earlier install of the same file, including a symlink left by older versions of the installer. Each copy is written to a temporary file and renamed into place, so processes still running the old binary keep running.
4. **Files folder.** It asks which folder agents use for Slack downloads and uploads: `attachment_get_data save=true` saves into it, and `files_upload path=` reads only from it. The default is the folder from your last install, or `~/Downloads/slack-mcp`. On a server without a desktop, a folder such as `~/slack-files` may suit better. It refuses your home directory or any folder containing it, because uploads may come from anywhere inside the folder. It creates the folder if it's missing and makes it private to you (mode 0700), including a folder that already exists, and asks again if it can't; the MCP server does the same each time it starts. Setup writes the answer as `SLACK_MCP_FILES_DIR` to the env file of each home it installs or updates.
5. **Setup.** It runs the interactive `slack-mcp-server setup`. Setup lists the homes saved from earlier runs and lets you add, remove or re-path homes before it starts. It doesn't look for the default `~/.claude` and `~/.codex`: adding one warns that using the default home isn't recommended (every session started without `CLAUDE_CONFIG_DIR` or `CODEX_HOME` would run as that agent) and asks you to confirm, defaulting to no. Then for each home:
   - **Bot name.** It asks for a bot name (see [Naming rules](#naming-rules)).
   - **Manifest.** It writes a Slack app manifest to `.install/manifests/<bot>.json` and offers to copy it to the clipboard. It tells you how to create a new app from the manifest, or update an existing app, and how to install it to the workspace.
   - **Tokens.** It asks for the app-level (`xapp-`), bot (`xoxb-`) and user (`xoxp-`) tokens, says where to find each, and checks them with Slack.
   - **Env file.** It writes `<home>/slack-mcp-server.env` (mode 0600) with the tokens, the files folder and permissive tool defaults. It doesn't ask about tools; edit the file to change them. To give one home a different files folder, edit its `SLACK_MCP_FILES_DIR`; the next `./install.sh` sets it back to the folder you answer there, unless you skip that home.
   - **Agent integration.** It installs the skill and hooks and registers the `slack` MCP server with the host. For agy, it also allows `slack-mcp-server chat` commands and the `slack` MCP tools in `~/.gemini/antigravity-cli/settings.json` (`permissions.allow`). For Codex, it also:
     - allows `slack-mcp-server chat` commands in `rules/default.rules`;
     - lets Slack MCP tools run without approval (`default_tools_approval_mode = "approve"`);
     - offers to remove a `codex-push.py` notify, which turn-end DMs replace.
   - **Codex app-server.** Each Codex home also needs a running app-server. Setup creates, enables and starts a service: on macOS a launchd agent, `~/Library/LaunchAgents/com.openai.<home dir without the dot>.app-server.plist`, and on Debian a systemd user service, `~/.config/systemd/user/com.openai.<home dir without the dot>.app-server.service`. The service runs `~/.local/libexec/codex-app-server-supervisor <codex>`, where `<codex>` is the `codex` found on `PATH` when the service file is written, and logs to `<home>/app-server-daemon/`. Setup also replaces the supervisor if it differs from the current one. If a service file already exists, setup checks it and offers to start it if it isn't running. After starting a service, setup waits for the daemon to answer and tells you which log to read if it doesn't. On Debian, setup enables lingering for your user (`loginctl enable-linger`), because systemd otherwise stops user services when you log out; if it isn't allowed to, it tells you the `sudo` command to run.
   - **Start script.** Each home also gets a start script beside the binary, named after the home's folder (`start-codex`, `start-codex-work`, `start-claude`, `start-claude-b`, …):

     ```bash
     start-codex-work [-m|--model <model>] [--repo-root <dir>] [codex args...]
     start-claude-b [--repo-root <dir>] [claude args...]
     start-gemini-b [--repo-root <dir>] [agy args...]
     ```

     agy's home is always `~/.gemini`, so its script is named after the home's bot instead (`start-gemini-b` for a bot named `gemini-b`). It runs `agy`, which reads `~/.gemini` on its own, and takes default arguments from `AGY_ARGS`. A `start-agy` from an earlier setup is renamed: setup keeps its `REPO_ROOT` and `AGY_ARGS` and moves it to `.install/backups`.

     The Codex script runs `codex --remote unix://` against the home's app-server; `-m daybreak` is short for `gpt-daybreak-blue-latest`. The Claude Code script sets `CLAUDE_CONFIG_DIR` to the home (and unsets it for the default `~/.claude`, which Claude Code reads without it) and runs `claude`. Both `cd` to the repo directory first: `--repo-root`, else `REPO_ROOT` set in the script, else the current directory. For a new script, setup asks whether to set a default `REPO_ROOT` (default yes) and for the directory, which must exist; on later runs it shows the current value and asks whether to change it (`none` clears it). `--repo-root` has no short form, so it never takes one of the agent's own flags: every other argument goes to the agent unchanged, and `--` passes everything after it. To pass arguments on every start, set `CLAUDE_ARGS` or `CODEX_ARGS` in the script, written as you would type them, for example `CLAUDE_ARGS='--foo bar --baz "two words"'`. They come before any arguments on the command line, and after `--remote`, `-C` and `-m` for Codex. Re-running the installer keeps these arguments, and the `REPO_ROOT` in the script, including one you edited by hand, unless you change it there. A script from before `REPO_ROOT` was renamed from `PROJECT_ROOT` keeps its value.

A home that already has an env file offers **Update** (keep tokens, refresh everything else), **Reinstall** (new bot and tokens) or **Skip**. Re-running `./install.sh` is safe:

- Every file it changes is backed up first (`<file>.bak-<timestamp>`), and files are written atomically. Start scripts are backed up to `.install/backups` instead, so no backups pile up next to the binary on your `PATH`.
- A config file that isn't valid JSON is left alone.
- Hooks and rules from an earlier install are replaced, not duplicated.

Setup saves the binary path, files folder and homes in `.install-state.json`, which is gitignored. A summary at the end lists every change. Restart running Claude Code, Codex and agy sessions after a first install. Codex asks you to trust the new hooks in its next session.

### Upgrading

To upgrade, pull and run `./install.sh` again; `make build` alone doesn't change the installed copy. At the end it restarts each home's running listener on the new binary (`slack-mcp-server chat --env-file <home>/slack-mcp-server.env listener restart --if-running`); a listener already on that build is left alone (`--force` restarts it anyway). Every session keeps its watches, cohort registrations and delivery marks, and messages posted during the restart are caught up. Hooks and chat commands use the new binary from their next run. A listener built before this command existed, or one that doesn't answer, is stopped with SIGTERM and replaced the same way. Restart succeeds only when the home's listener then reports the new build; otherwise setup lists the failure under **Listeners**, prints the command that starts it, and exits non-zero.

A restart keeps what the state file holds. Approval answers live only in the listener's memory, so before stopping it waits up to 5 seconds for the waiting hooks to collect the ones already given, and refuses to stop (the restart fails; run it again shortly) if any are still uncollected, or while you are still clicking request buttons (each click holds it for 2 seconds). A click or reply that arrives during the restart itself is not recorded: the request's thread gets a note asking you to answer again, and the request stays live. The listener also finishes every delivery already under way (messages, a new watch's backlog, cohort notices) and marks it delivered before it exits, and starts none after the restart begins: those are left to the new listener (a new watch's requested backlog is kept in the state file for it), so nothing arrives twice or goes missing. Cohort mentions waiting to be re-checked are kept in the state file. A catch-up sends a watch's requested backlog in full plus the newest 50 messages the agent has not acknowledged since it joined the channel, oldest first, in parts of up to 50 when needed. Every catch-up notice gives the total and tells the agent to read all of it before acting, since a later message may change or cancel an earlier one, and says how many older unacknowledged messages were not sent. Live messages wait until a catch-up has been sent in full. A catch-up or live delivery that fails is retried by the listener's sweep (within a minute, then backing off), so an agent waiting on the rest of a catch-up is not left waiting until the next restart. A listener stopped with SIGTERM (one built before this command existed, or one that doesn't answer) gets none of these waits.

Running sessions don't need a restart, with one exception: each session's MCP server (the `conversations_*` and other Slack tools) is a process Claude Code or Codex started, and it stays on the old binary until that session restarts, or until `/mcp` reconnects it in Claude Code. Restart sessions only when a release changes those tools, or when setup changed a home's hooks or MCP configuration; the setup summary names any home that needs it.

`slack-mcp-server chat listener stop` stops a home's listener without starting another.

### agy (Antigravity CLI)

[agy](https://antigravity.google/product/antigravity-cli/), Google's Antigravity CLI, works like the other hosts, with these differences:

- **One home.** agy always uses `~/.gemini` and has no setting for another one, so you can install one agy bot per OS user. In setup, add the home `~/.gemini` (it is detected as agy; choosing agy for any other path is refused). There is no default-home warning for it.
- **Where setup writes.** The hooks go in `~/.gemini/config/hooks.json` as the `slack-agent-chat` group, the skill in `~/.gemini/config/skills/slack-agent-chat/`, the allow rules in `~/.gemini/antigravity-cli/settings.json`, and the MCP server is registered with `agy mcp add`. The env file is `~/.gemini/slack-mcp-server.env`.
- **Delivery.** Each agy session runs a local language server; `chat watch start` records its address and CSRF token, and the listener delivers with `agy agentapi send-message`. A notice longer than 32 KB arrives in parts marked `(continued, part N of M)`. The watch ends when the agy process exits (its server goes away); a new conversation in the same agy process takes the watch over. Subagent conversations cannot watch. The agent should run `chat` commands outside agy's terminal sandbox, which blocks the network; the skill tells it to.
- **Hooks.** agy has no prompt-submit hook, so `agy-relay-hook` runs on `PreInvocation`, before the first model call of a turn whose prompt is new. If the relay fails, it stops the turn and shows you why. Typing the same `%agents:` prompt twice in a row relays only the first. `agy-ask-hook` sends `ask_question` to Slack like `ask-hook`. `agy-stop-hook` reads the conversation's transcript to tell turns you typed from turns Slack started; agy cuts very long responses short in its transcript, so the DM may end with a note saying so. There is no equivalent of `denied-hook`.

## Uninstall

```bash
./uninstall.sh
```

`uninstall.sh` rebuilds the binary (so an older build never runs) and starts the interactive `slack-mcp-server uninstall`. It lists the homes it finds and asks about each one separately. The answer defaults to **no**, so you must say yes for each home explicitly.

For each home you confirm, it removes:

- the SlackAgentChat hooks;
- the skill, after backing it up;
- the MCP registration;
- for Codex, the `chat` rule and the `approve` setting;
- for agy, the permission rules setup added;
- `slack-mcp-server.env`, without asking.

If a home's folder no longer exists, it skips the files and still cleans up what lives outside the folder.

It also asks, defaulting to **yes**, whether to:

- remove the app-server service (Codex homes only; other processes might be using it);
- delete the home's start script.

Backups of the plist or unit file and start script go to `.install/backups`. On Debian, lingering stays on, since other services may rely on it; `loginctl disable-linger` turns it off.

When no installed home is left, it offers to remove the installed binary and the `slackmcpctl` next to it. The summary reminds you to delete the Slack apps you no longer need at https://api.slack.com/apps.

## slackmcpctl

`slackmcpctl` controls the Codex app-server services (launchd agents on macOS, systemd user services on Debian) and the `slack-mcp-server` processes of each home:

```bash
slackmcpctl restart   [--killmcp] [all | NAME...]  # stop the services, kill their leftover app-server processes, start them
slackmcpctl pause     [--killmcp] [all | NAME...]  # stop the services and keep them stopped, across restarts too
slackmcpctl resume    [all | NAME...]              # start paused services
slackmcpctl uninstall [--killmcp] [all | NAME...]  # stop the services and delete their plists or unit files
slackmcpctl killmcp   [all | NAME...]              # kill the homes' slack-mcp-server processes
slackmcpctl status    [all | NAME...]              # show what's running for each home
```

`NAME` is a home's folder name without the leading dot. For example, `codex-f1` stands for `~/.codex-f1`, whose service is `com.openai.codex-f1.app-server`. Wildcards work if you quote them, so `'codex*'` matches every Codex home and `'claude*'` every Claude home. Claude homes have no service, so they only match `slack-mcp-server` processes.

A process belongs to a home when it was started with `--env-file <home>/slack-mcp-server.env`. That includes the listener and each session's MCP server. After `killmcp`, reconnect a Claude Code session's MCP server with `/mcp`. `--killmcp` combines `killmcp` with `restart`, `pause` or `uninstall` for the same homes.

`all` covers every service, plus every home with app-server processes running even if it has no service (for `resume`, services only). With `killmcp` or `--killmcp`, it also covers every `slack-mcp-server` process started with an env file. For a home without a service, `restart`, `pause` and `uninstall` only kill its app-server processes, and nothing starts them again. With no names, `slackmcpctl` lists the candidates in alphabetical order with their state and asks which to use. Answer with numbers separated by commas; ranges like `2-4` also work.

`status` changes nothing and doesn't ask; with no names it shows every home. For each home it lists:
- the service's state (running, stopped, paused or not loaded) and its supervisor PID;
- each app-server process (daemon, app-server, code-mode host) with its release and uptime;
- each `slack-mcp-server` process with what it is (listener, MCP server, a hook or `setup`), its uptime, and the process that started it.

`slack-mcp-server` processes without an env file are listed last.

```
codex-f1
  service          com.openai.codex-f1.app-server: running (supervisor pid 23137)
  app-server       pid 23180  0.163.0, up 01:45
  daemon           pid 23215  0.163.0, up 01:44
  slack-mcp-server pid 23639  MCP server (stdio), up 00:47, parent 23180 (codex app-server)
```

`restart` stops every selected service before starting any. Stopping a service then kills any of its home's app-server processes still running: SIGTERM first, then SIGKILL for any still alive after 5 seconds.

## Using it

- **Start a project:** ask an agent to "start a Slack chat for project X with codex and claude". The agent invites only the agents and people you name; you are always invited.
- **Join a project:** ask an agent to join project `X`. It runs `chat project join X`, optionally with `--backlog N` to read recent history.
- **Just watch a channel:** ask an agent to watch `#X`. It runs `chat watch start --channel X` and sets up no project channels.
- **@mention an agent anywhere:** if its bot isn't in the channel, Slack offers to add it. Once added, or if the bot was already there, the agent's session watches the channel by itself and gets the mention.
- **Talk to everyone** in `#X`, or to one agent in `#X__<you>_<agent>`.
- **From any session's prompt:** `%agents: …` posts to that session's project channel (or the only channel it watches) as you.
- **Check delivery:** `slack-mcp-server chat watch status`. Listener state and logs are in `<home>/slack-agent-chat/`.

`slack-mcp-server chat --help` lists every command.

## MCP tools

Tools that only read are always on. Tools that change something are each gated by a `SLACK_MCP_*_TOOL` setting in the env file. Most take `true` or a comma-separated allow-list or deny-list of channels.

| Tool | Installer default |
|---|---|
| `conversations_history`, `conversations_replies`, `reactions_get` (who reacted with what; needs `reactions:read`), `conversations_search_messages` (user token), `conversations_unreads` (user token), `channels_list`, `channels_me`, `users_search`, `usergroups_list`, `usergroups_me` (list) | always on |
| `conversations_add_message` | on |
| `conversations_join`, `conversations_leave` | on |
| `conversations_rename`, `conversations_set_topic`, `conversations_invite` | on |
| `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `usergroups_me` join/leave | on |
| `attachment_get_data` | on |
| `files_upload` | on |
| `reactions_add`, `reactions_remove`, `conversations_open`, `conversations_create`, `conversations_mark` | off |
| `conversations_delete_message`, `conversations_invite_shared` | off |

File transfers go only through the files folder that `install.sh` asks for (`SLACK_MCP_FILES_DIR`, default `~/Downloads/slack-mcp`). Downloads and uploads are limited to 64 MiB, and inline content to 1 MiB.

The server also provides two resources, `slack://<workspace>/channels` and `slack://<workspace>/users`, which are CSV directories of channels and users.

See [Configuration and Usage](docs/03-configuration-and-usage.md) for every setting and tool parameter.

## Configuration

Each home's settings live only in `<home>/slack-mcp-server.env`; environment variables aren't read. The server refuses the file if other users can read it. Without `--env-file`, the server uses the env file of the detected session's home (`${CODEX_HOME:-~/.codex}` or `~/.claude`) and exits if that file is missing.

Only Slack app tokens are supported (`xoxb`, `xoxp`, and `xapp` for Socket Mode); browser session tokens are not. Stdio is the normal transport. SSE and HTTP listen on 127.0.0.1 and need `SLACK_MCP_API_KEY`.

More detail:

- [Authentication Setup](docs/01-authentication-setup.md)
- [Installation](docs/02-installation.md)
- [Configuration and Usage](docs/03-configuration-and-usage.md)
- [Slack Agent Chat](docs/04-slack-agent-chat.md)

## Development

```bash
make build   # build/slack-mcp-server
make test    # go test -race ./...
npx @modelcontextprotocol/inspector ./build/slack-mcp-server --transport stdio --env-file ~/.claude/slack-mcp-server.env
```

## License

MIT; see [LICENSE](LICENSE). Originally written by Dmitrii Korotovskii ([korotovsky/slack-mcp-server](https://github.com/korotovsky/slack-mcp-server)). This is not an official Slack product.
