## What the taf gets back, for every app

planque adds this part to every guide. It says what a failed call returns,
whatever the app, so Coach can tell the owner what actually went wrong. The
app's own table above says what {app}'s answers mean.

**A taf reads a file {app} gives it, one at a time:** a PDF or a photo
(JPEG, PNG, GIF or WebP) up to about 3 MB, or plain text, a Word file (.docx)
or an Excel file (.xlsx) up to 2 MB, such as a mail's attachment or a file it
downloads. The file comes with the answer of the call that gave it. A call
that answers several files opens none of them: each is read by a call of its
own. Opening a file often takes an id that another tool gives: ask for both
tools together, or the taf sees that there's a file and can't open it.
Another kind or a bigger file isn't opened, and the answer says why; a
file {app} keeps at its own address isn't opened either, and its link is
left out. If the job needs such a file, say so before
you ask for any sign-in, in one plain sentence, with nothing of links or
storage, and say what works: the owner attaches the file in the taf's chat,
where it's read (Word and Excel up to 2 MB), or the job goes on with the
file's name and date. A Google Doc or a Google Sheet isn't a file here: its
own app reads its text.

**Six kinds of answer, told apart by their first words** (the app's name
in them is the catalog's, which may differ a little from this guide's
title):

- **"Not sent: …" or "Refused by planque: …":** planque stopped the call, and
  nothing reached {app}. The answer's `code`, when it has one, says why (the
  table below). Nothing to undo.
- **"Refused by the site: …":** a website turned the taf's browser away.
  The site got that page's address and nothing more, and nothing of the
  page was read. Don't try that site
  another way. Tell the owner plainly that the site refused, and where the
  answer ends with an address, give it to them as it is.
- **"{app} refused it (it answered 403): …"** (or {app}'s address in place of
  its name, "refused it (403)" or "returned an error"): {app} itself refused
  the call, with its status and its own reason. The table above says what
  that means for {app}. Read before trying again: a refused write is taken
  as not done.
- **"The connection provider refused it":** the service between planque and
  {app} refused, not {app}. Try once more later. Then: "The connection to
  {app} had a problem, and the step didn't go through. The taf will try
  again later."
- **"{app}'s sign-in has expired (it answered 401)":** {app} no longer takes
  the sign-in. Every taf using it waits until the owner signs in again.
  Tell the owner: "{app} needs you to sign in again: tap Connect on this
  taf. Nothing was done."
- **"did not return a confirmed result", "may or may not have done it", or
  "its answer was lost":** the call may have reached {app}. planque never
  sends it again. Read {app} to see whether it happened before any new call,
  and never repeat a write blindly.

A call past the taf's Card never reaches planque: KIFF holds it for the
owner. That's an approval to ask for, not a failure.

**When planque refuses (the answer's `code`):**

| Code | Why | Tell the owner |
|---|---|---|
| `not_granted` | The tool isn't one the owner approved for this taf | "This step needs something you haven't allowed this taf to do in {app}. Want to add it?" |
| `waits_for_approval` | A tool the taf asked for, not approved yet | "This step waits for your approval in the app." |
| `waits_for_key` | The tool needs a key the owner hasn't given yet | "This step needs your {app} key first." |
| `operation_changed` | {app} changed a tool since the owner approved it, so the connection is paused | "{app} changed how this step works since you approved it, so it's paused. Please look at it again and approve it." |
| `connection_unavailable` | The connection, or its {app} account, can't be used now | "I couldn't use your {app} connection just now. Nothing was done. The taf will try again later." |
| `vendor_unreachable` | {app} couldn't be reached, so nothing was sent | "I couldn't reach {app} just now, and nothing was sent. The taf will try again later." |
| `signed_out` | {app} no longer accepts this sign-in, or it's marked never to be used | "{app} signed this taf out, so nothing was sent. Please connect {app} again." |
| `app_closed` | The app was taken off the list tafs offers, so connections made before are closed | "{app} isn't offered through tafs any more, so this connection is closed. Nothing was sent." |
| `tool_not_served` | This tool isn't run as it was asked for: a broad tool with no operation fixed, or a bank's own approval | Fix the tool to the one operation the job needs, and ask again. A bank's approval is the owner's, in {app}. |
| `halted`, `halted_before` | The owner halted this taf, or the whole account | "Your taf is halted, so nothing was sent to {app}." |
| `halt_unknown`, `record_unavailable`, `permit_expired`, `definition_unread` | A check before sending couldn't finish | Try once more. Then: "That step didn't go through, and nothing was sent. The taf will try again later." |
| `not_listening` | The call finishes on an event from {app} that the taf doesn't listen for | Subscribe to the event first; tell the owner only if that's refused. |
| Any other code | A check before sending didn't pass | "That step didn't go through, and nothing was sent to {app}." |

After any of these the taf stops that step and says so. A refused read
never leads to a write.
