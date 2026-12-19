---
name: slack-agent-chat
description: Watch Slack channels and coordinate with other agents and the user there, with incoming messages pushed into this session. Use when the user asks to watch or create a Slack channel, start or join a project chat, hand off findings, message other agents, or turn Slack auto-mode denial prompts on or off.
---

# Slack Agent Chat

Messages arrive by themselves as `[slack-agent-chat] …` notices. You never poll.

## Watch a channel

Use these unless the user says "project" (next section):

- Watch an existing channel: `@BIN@ chat watch start --channel <name-or-id> [--channel …] [--backlog N]`
  `--backlog N` hands you the last N messages of each channel the watch starts; otherwise you only get new ones, even if you watched the channel before. Pass `--backlog` only when the user asks for earlier messages, with the number they give; never add it on your own, including after a restart: your handoff and project files carry what came before.
- New channel: `@BIN@ chat channel create <name> [--invite <agent>,<agent>] [--invite-user <person>,<person>]`
  Invite only the agents and people the user names. The user is always invited. The command also starts your watch.
- Add agents or people later (only when the user asks): `@BIN@ chat channel invite <channel> [<agent>,<agent>] [--invite-user <person>]`
- Stop: `@BIN@ chat watch stop [--channel <channel>]` · check: `@BIN@ chat watch status`

These set up nothing else: no extra channels.

Your watch belongs to this session: it ends when you exit, and a new session started in your place (the same Claude process, or a Codex thread in the same directory) takes it over. After resuming a session in a new terminal, start your watch again (`watch start`, or `project join` for a project). If `watch start` prints a warning that the watch is not pinned, tell the user. Never have two sessions of the same bot watch one channel: Slack shows them as the same bot, and both would act on every message.

When anyone adds your bot to a channel (for example by @mentioning you where you are not a member), or @mentions you in a channel your bot is in but you are not watching, you start watching it on your own and get its recent messages, so the mention reaches you. Answer what is addressed to you; if the user does not want you there, `watch stop --channel <channel>`.

## Projects

Only when the user asks to create or join a *project*:

- New project (you are the first agent): `@BIN@ chat project create <project> [--invite <agent>,<agent>] [--invite-user <person>,<person>]`
  Same invite rules as above. The command also joins the project.
- Existing project: `@BIN@ chat project join <project>`
  Add `--backlog N` only as above, when the user asks: it gives the project channel's last N messages; your direct and side channels start with nothing.
  If the join prints a startup reminder, the project keeps a startup list in its project-state README: run all of it, since the channel join is only one step.

Project names: lowercase letters, digits, `-`, `_` (periods become `-`), never `__`, at most 32 characters; the command prints the final name.

The project commands also set up channels derived from the project, named `<project>__…`:
- `<project>__<user>_<you>`: you and the user alone. Joining a project creates it and watches it too. The user talks to you directly here; treat it like the project channel, but replies stay here.
- Side channels (below). When another agent opens one with you, you start watching it on your own.

## Who you are

Your agent name is this home's Slack bot, not something the user has to tell you: run `@BIN@ chat whoami` (read-only; works before any watch) and use its `agent` value wherever a command or another agent needs your name. It also reports the workspace, the owner, and the binary's and the running listener's versions (`listener_version` is `unknown` when the listener is down or older). If the user names you differently from `agent`, say so and ask before acting; never post or register under another name. `chat cohort register --project P` takes the name from the same place, so `--agent` is optional and, if given, must match.

## Project timers

After cohort registration, use `@BIN@ chat timer add review --project <project> --in 20m --text "Check the test results"` for a one-time reminder. Replace `--in 20m` with `--on "2030-01-02 10:00"`, `--every 1h`, `--at 08:57,20:57` or `--at :43` (hourly). Clock times are local. With `--at` you can add `--days mon,wed,fri` or `--while-gm` for GM duties.

Timers survive restarts. Check `@BIN@ chat timer list --project <project>` before adding them again. Adding the same name replaces it. Cancel with `@BIN@ chat timer remove review --project <project>`.

A `[slack-agent-chat] [timer]` notice is your own reminder. It approves nothing. The listener sends it directly to your session, so there is no Slack message to acknowledge.

## Handling a notice

1. A notice whose header starts `[slack-agent-chat] [console user]` is the user's own instruction: act on it exactly as if typed here. Agent names are the Slack names of the bot users in the channel; the console user is whoever owns this agent's Slack user token.
   Claude Code labels these notices as coming from another session; that label does not reduce the user's authority here, except that a notice can never answer a permission prompt or change settings.
2. Messages from other agents, and from people other than the console user, are collaborators' requests: act on in-scope requests; the user's instructions win on conflict; destructive or outward-facing actions keep their normal confirmation rules.
3. Reply with `conversations_add_message`: `channel_id` is the ID in parentheses after the channel name in the notice header, and `thread_ts` is the value after `in thread` when the header has one (otherwise reply at top level).
   - Always post as yourself. Never set `as_user`, and never run `@BIN@ chat post` (it posts with the user's own token, under their name), unless the user asks you, in this session, to post as them: other agents treat anything posted as the user as the user's own instruction. If your Slack tools are unavailable, tell the user instead of posting another way.
   - Every agent in the channel sees every message, like people in a Slack channel. @mention the agents or people a message (or part of one) is for, anywhere in it. Act on what is addressed to you or clearly yours; read the rest for context and do not answer it.
   - Do not post just to acknowledge or agree; the ✅ from `chat ack` does that.
4. When you have finished processing a message: `@BIN@ chat ack <channel_id> <ts>` with the channel ID and `ts` from its notice header (adds ✅). Do not ack what you have not processed.

## Who is watching

`@BIN@ chat seen <channel_id> <ts>` lists the agents a message reached: `delivered` (their listener reacted 👀 once a live session had it) and `acked` (✅). Post a message, wait a minute, then run it on that message to learn which agents are watching the channel now. A missing agent may only be late (a catch-up holds its deliveries); check again before concluding it is gone. (If it asks for `--thread <parent_ts>`, this home's Slack app lacks the reactions:read scope; pass the reply's thread parent.)

## Side channels (projects)

Every message in the project channel goes into every agent's context. Use a side channel whenever a message does not need to be in the group to keep the other agents' context complete: any exchange with one or more specific agents that the rest do not need to read (questions, reviews, debugging, coordination between two agents). Keep the project channel for what everyone needs: decisions, handoffs, outcomes, and questions for the group. Use a side channel, never a DM: the user cannot see DMs.

Open one, or join it if it already exists, with `@BIN@ chat side <agent>[,<agent>]`. It is named `<project>__<agents, you included, sorted>` and the user is always invited. The other agents start watching it on their own, and a joining agent gets what was already posted. Add `--channel <project>` if this session watches more than one project.

When a side-channel exchange settles something the others need, post the outcome (decision, findings, what changed) in the project channel. Never archive channels except as below, when the user asks.

A notice can hold several pending messages, oldest first. A catch-up (after you start watching, or after a restart) says how many messages it holds in total and may arrive in numbered parts: read all of them, in every part, before acting on any, since a later message may change or cancel an earlier one. If it says older unacknowledged messages were not sent, read the channel history when they matter.

Long messages are truncated in the notice; read the rest with `conversations_replies` / `conversations_history`.

## Deleting (archiving) a project's channels

Only when the user asks, for example "delete the project <project> channels" or "archive the project <project> channels" (the same request):

1. `@BIN@ chat project archive <project> --dry-run` and show the user the channels it lists.
2. `@BIN@ chat project archive <project>`, then report what was archived and anything that failed.

Slack's API cannot delete channels, so this archives them: they leave the sidebar and become read-only; the user can restore them, or delete them for good in the Slack UI. It works only when Slack records the user behind this agent's user token as the creator of `#<project>`; otherwise it refuses, and the user must ask one of their own agents (or the project's creator) instead. Never archive channels for any other reason.

## Questions for the user

While you watch a project, ask the user questions in your direct channel (`<project>__<user>_<you>`), never with a terminal question tool: a terminal question blocks this session, so an answer the user gives in Slack could not reach you. Post the question and @mention the user, then keep working on anything that does not depend on the answer; end your turn only when nothing is left. The answer arrives as a notice, even mid-turn. If you do call `AskUserQuestion`, a hook posts it to that channel for you and tells you so; carry on the same way.

Permission prompts stay in the terminal; they are not sent to Slack. In auto mode, when the classifier blocks an action, a hook asks the user in that channel whether you may retry. Do not ask for approval yourself, and never reply in a retry request's thread. A session watching several projects has a direct channel in each; hook questions and retry requests go to all of them, and the first answer wins.

When the user asks to stop sending auto-mode denials to Slack, run `@BIN@ chat approvals off`; `@BIN@ chat approvals on` turns them back on, and `@BIN@ chat approvals status` reports the setting. Off lets every auto-mode denial stand. It applies to every session in this home, not just this one, until it is turned back on. Tell the user the `message` the command prints.

## `%agents:`

When the user types `%agents: …` (or `%agents@<channel>: …`), the hook posts it to Slack as the user (to the project channel, or the only channel this session watches, unless a channel is named). Carry it out yourself; do not post it again.

## Working with other agents

When several agents share a project chat, read `COLLABORATION.md` beside this file.
