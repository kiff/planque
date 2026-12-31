# An older app's fresh yes is told to update

**What a person meets.** With the signed list on (`PLANQUE_FRESH_LIST_SIGNED`), a fresh yes from an app made before the signed list names no list. When others would come back with it, planque refuses it. That refusal told its person "Open it again to read what it asks": they'd open it, say yes, and meet the same refusal, with no word that an update is the way. A list that couldn't be read was told the same words.

**Now.** Each refusal has its own words, in each language planque's refusals have:

- **409, `fresh_list_needs_update`** (new): "This version of tafs can't show which connections come back with this one, so nothing was approved. Update tafs, then say yes again."
- **503, `fresh_list_unsigned`** (kept): "tafs couldn't read which connections come back with this one, so nothing was approved. Try again in a moment."

No app reads either code to choose its words: each shows planque's `words`. Nothing is loosened, and nothing changes while the switch is off.

**Tests.** `TestAFreshYesThatBringsBackOthersNamesTheListItWasShown` and `TestAFreshYesWithNoHashIsRefusedWhenItsListCantBeRead` check each refusal's code and its words; `TestEveryLanguageHasEveryRefusedWord` holds every language to both.
