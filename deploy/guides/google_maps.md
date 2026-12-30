# Google Maps

Checked: 2026-11-14 · Sources: the connection service's Google Maps tool
definitions as planque reads them (24 tools, [generated](generated/google_maps.md)),
and Google's Maps Platform reference.
Failure table checked against planque's answers on 2026-11-16.

## How it connects

- **A sign-in to Google**, held by the connection service. The catalog lists
  the tools; all but two only read public map data. Nothing of the owner's is read: no saved
  places, no location history.
- **One approval for the sign-in, one for the tools and the Card.**

## Tools a job usually needs

| Tool | What it does | Read or write | Keep |
|---|---|---|---|
| `GOOGLE_MAPS_TEXT_SEARCH` | Finds places from words ("bakeries in Lyon") | read | **each place's id** |
| `GOOGLE_MAPS_NEARBY_SEARCH` | Finds places of a type near a point | read | place ids |
| `GOOGLE_MAPS_GET_PLACE_DETAILS` | Reads a place's address, hours, phone, site | read | |
| `GOOGLE_MAPS_GEOCODE_ADDRESS_WITH_QUERY` | Turns an address into coordinates | read | the coordinates |
| `GOOGLE_MAPS_GEOCODE_LOCATION` | Turns coordinates into an address | read | |
| `GOOGLE_MAPS_GET_ROUTE` | Gives a route's distance and time, by car, foot, bike or transit | read | |
| `GOOGLE_MAPS_COMPUTE_ROUTE_MATRIX` | Gives times between several starts and ends | read | |
| `GOOGLE_MAPS_GET_TIME_ZONE` | Gives a place's time zone | read | |
| `GOOGLE_MAPS_AUTOCOMPLETE` | Suggests places as a name is typed | read | place ids |

**What to keep:** a place's id. A place's details change (opening hours, a
new phone number); its id rarely does. Read the details again when they matter, and search again for a place whose id is no longer found.

**Ask for fewer fields.** A search can say which fields it wants. Asking only
for the name, address and id costs less than asking for everything, and
answers faster.

## What its tools don't say

- Google's terms allow keeping place data, beyond the place's id, only for a
  short time: a list of places kept for their contact details goes against
  them.

## Access and plans

- **Maps calls are paid for per call,** with a free allowance each month.
  A job that searches hundreds of places a day can use it up, and every
  call past it is billed.
- **Results are limited:** a search answers at most 20 places, with a few
  more pages for some searches.
- **Keeping place data:** only a place's id may be kept long term; addresses
  and hours are read again when needed.

## When it fails

The rows are Google Maps's own answers: a refusal reaches the taf as
"Google Maps refused it (it answered …): …", with Google Maps's reason.
planque's own refusals, and an expired sign-in, are in the part below.

| What the taf gets | Why | Tell the owner |
|---|---|---|
| A result: no results (`ZERO_RESULTS`) | Nothing matched | "I didn't find any place matching that. Want to try other words or a wider area?" |
| Refused, over the allowance (`OVER_QUERY_LIMIT`, 429) | The month's or minute's allowance is used | "Google Maps' allowance is used up for now. The taf will try again later." |
| Refused (`REQUEST_DENIED`, 403) | The connection's access to Maps isn't set up | "Google Maps isn't available on this connection right now." |
| Refused (`INVALID_REQUEST`, 400) | An address or field the API didn't accept | Fix the input and try once; tell the owner only if it fails again. |
| Refused (404), not found | The place's id changed (it moved or closed) | Search for it again by name; if nothing is found: "That place isn't on Google Maps any more. It may have closed." |
