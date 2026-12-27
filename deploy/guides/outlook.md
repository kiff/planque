# Outlook

Checked: 2026-11-14 · Sources: the connection service's Outlook tool
definitions as planque reads them (317 tools, [generated](generated/outlook.md)),
and Microsoft's mail and calendar API reference.
Failure table checked against planque's answers on 2026-11-16.

## How it connects

- **A sign-in to Microsoft**, held by the connection service: a personal
  Outlook account, or a work or school one. The grant's catalog lists the tools and,
  with a known sign-in, puts the ones its access doesn't cover under
  `unusable`, with why. Offer only what's under `tools`.
- **A held sign-in is reused** for a new taf when it covers the tools asked:
  ask for every tool the job needs, mail and calendar, in the first request.
- **One approval for the sign-in, one for the tools and the Card.**
- **A work account's admin** may have to approve the app before anyone in the
  business can sign in. The owner then sees "Need admin approval".

## Tools a job usually needs

Outlook has hundreds of tools; most jobs need these.

| Tool | What it does | Read or write | Keep |
|---|---|---|---|
| `OUTLOOK_QUERY_EMAILS` | Lists messages matching a filter (sender, date, unread, folder) | read | message ids, conversation ids |
| `OUTLOOK_SEARCH_MESSAGES` | Finds messages by words | read | message ids |
| `OUTLOOK_GET_MESSAGE` | Reads one message | read | its conversation id |
| `OUTLOOK_GET_PROFILE` | Reads the signed-in person's name and the name they sign in with (`User.Read`), which may be another mailbox's address | read | nothing: ask the person where their mail should go |
| `OUTLOOK_LIST_MAIL_FOLDERS` | Lists the mailbox's folders | read | folder ids |
| `OUTLOOK_LIST_OUTLOOK_ATTACHMENTS` | Lists the files attached to one message | read | attachment ids, file names |
| `OUTLOOK_DOWNLOAD_OUTLOOK_ATTACHMENT` | Opens one attached file, by the attachment id and file name the list gives | read | the file |
| `OUTLOOK_CREATE_DRAFT` | Writes a new draft; sends nothing | write | **the draft's id** |
| `OUTLOOK_CREATE_DRAFT_REPLY` | Writes a reply as a draft | write | **the draft's id** |
| `OUTLOOK_SEND_DRAFT` | Sends a draft as it is | write, outside | |
| `OUTLOOK_REPLY_EMAIL` | Sends a reply at once | write, outside | |
| `OUTLOOK_SEND_EMAIL` | Sends a new email at once | write, outside | |
| `OUTLOOK_MOVE_MESSAGE` | Moves a message to a folder | write | |
| `OUTLOOK_LIST_EVENTS` | Lists calendar events | read | event ids |
| `OUTLOOK_FIND_MEETING_TIMES` | Suggests times when people are free | read | |
| `OUTLOOK_CALENDAR_CREATE_EVENT` | Creates an event, with or without guests | write | **the event's id** |
| `OUTLOOK_UPDATE_CALENDAR_EVENT` | Changes an event | write | |

**Start with drafts.** "Draft, and let me check" is a read plus
`OUTLOOK_CREATE_DRAFT_REPLY`. Offer a sending tool only when the owner asked
for sending, and say every send waits for their yes.

**What's in an attached file** (an invoice's total, a signed form) takes both
attachment tools: a message says that it has a file, and only the list gives
the id that opens it. Ask for the two together when the job reads invoices,
receipts or any other file people send.

**A send the owner checks is `OUTLOOK_SEND_EMAIL`,** with the To, the
subject and the body in the call, so the held send shows the message as it
will leave. A reply goes to the address read from the message, under its
subject with "Re: ". Not `OUTLOOK_SEND_DRAFT` or `OUTLOOK_REPLY_EMAIL`: a
held one names only a message's id, so the owner would approve a message
they can't see. "Draft, then send when I confirm" is one `OUTLOOK_SEND_EMAIL`,
held: the held send is the check.

**What to keep:** a draft's id, to update or read that draft; a message's
conversation id, to reply in the right thread; each event's id.

**Guests get an invitation** when an event with attendees is created or
changed. The Card says so.

## Don't offer

- Deleting for good (`OUTLOOK_PERMANENT_DELETE_MESSAGE`) and deleting
  messages or folders, unless the job is about cleaning up and the owner
  sees each one.
- Mail rules (`OUTLOOK_CREATE_EMAIL_RULE`) and forwarding: they change what
  happens to every future email.
- Calendar sharing (`OUTLOOK_CREATE_ME_CALENDAR_PERMISSION` and the other
  permission tools): it decides who sees the owner's calendar.
- Teams chats, groups and planner tasks: they act beyond the owner's own
  mailbox and need their own job.

## Access and plans

- **Any Microsoft account works,** personal or business. Shared mailboxes
  and other people's calendars need access the owner has been given.
- **Sending caps are Microsoft's:** 10,000 recipients a day on most
  business plans, with no more than 30 messages a minute. Personal accounts
  have lower caps, which aren't published for free accounts.
- **Attachments:** up to about 3 MB in one step; larger ones go by an upload
  session, which the tools do in parts.
- **Rate:** Microsoft limits each mailbox to about 10,000 calls in 10 minutes.
  A job reading thousands of messages should page and pause.

## When it fails

The rows are Outlook's own answers: a refusal reaches the taf as "Outlook
refused it (it answered …): …", with Outlook's reason. planque's own
refusals, and an expired sign-in, are in the part below.

| What the taf gets | Why | Tell the owner |
|---|---|---|
| At sign-in: "Need admin approval" | A work account whose admin hasn't approved the app | "Your Microsoft admin needs to approve this connection first. Ask them, or connect a personal account." |
| Refused for missing access (403) | The sign-in didn't give this tool's access: reading only, say, and the tool sends | "Outlook is only partly connected: this step needs access you didn't give. Sign in again and allow it, or do without this step." |
| Refused (429), too many calls | Over Microsoft's limit for the mailbox | "Outlook asked us to slow down. The taf will try again in a few minutes." |
| Refused, sending limit reached | The day's sending cap | "Outlook's daily sending limit is reached. The rest goes tomorrow." |
| Refused (404), message not found | Deleted, or moved to a folder the taf doesn't read | "That email isn't there any more. The taf will skip it." |
| Outlook's sign-in has expired (401) | Removed, password changed, or expired | "Outlook needs you to sign in again. Nothing was sent." |
