# A connect line names the app, and not the taf

**What a person met.** A taf was renamed while its first card waited ("make it Thursday"), and the card's connect line still said 'Connect Outlook for "Friday call-back list"'. planque writes that line once, when the app is asked for, so it kept the name the taf had then.

**Now.** The four lines planque stores for a managed connection (a new sign-in, one already held, a key, a token) name the app alone, in every language planque has: "Connect Outlook. Your Outlook sign-in is kept by our sign-in partner; the taf never sees it." The taf is named by the card around the line, from tafs cloud, which holds its name now. No copy of the name is kept here to go stale.

**What the phone signs** is unchanged in what it binds: the request, with the taf's own id, is in the digest as before. Only its words lose the name. A connection asked before this keeps the words it was asked with.

**Tests.** `TestASignInThatStandsIsTakenUpForATafThatWrites` holds the signed line to no taf name; the connector tests read the shorter line for a new sign-in, a held one, a key and a token.
