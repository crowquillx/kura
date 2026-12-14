# 0014. AniDB's rules are enforced in the client, persisted, and not overridable by callers

Date: 2026-11-30. Status: Accepted. Implemented in `internal/anidb`.

## Context

AniDB bans clients. Its rules, as far as they could be read (`research/anidb-identification.md`, sections 1.5 to 1.7, and that document's first unresolved question about how they were read):

- UDP: one packet every two seconds in bursts, one every four seconds "over an extended amount of time"; packets over the limit are "dropped without feedback"; "abusive clients may be banned completely".
- A client "should locally cache FILE/EP/ANIME/GROUP/... info wherever possible for extended amounts of time"; a later API version "might enforce this by banning clients which ask for the same information more than once every week/month".
- HTTP, second-hand: at most one request every two seconds, and the same dataset more than once a day can get the client banned. A ban arrives as an error document.
- Every client must be registered. A ban falls on the client name, so one misbehaving installation harms every installation of Kura.

Kura has several things that want AniDB: a scheduled metadata backfill, a refresh button, file lookups after every acquisition, a test button, a command line. Any of them, written carelessly or called in a loop, breaks a rule. A rule that each caller has to remember will be broken.

## Decision

1. **One limiter per channel, inside the client.** `internal/anidb` is the only package that talks to AniDB, and every request passes `Limiter.Acquire` first. Callers cannot reach the socket or the HTTP client.
2. **Four seconds between requests, always.** The burst allowance of the UDP rule is not implemented. The HTTP channel uses the same four seconds although two are reported to be allowed.
3. **A daily budget per channel** (HTTP 100, UDP 500, images 50 by default; an operator may change them within fixed upper bounds). A request over the budget is refused without being sent.
4. **A persistent cache with a re-fetch age the caller cannot go below.** Seven days for a finished anime, one day for an airing one. "Force" lowers the age to 24 hours and no further. No code path asks for the same anime twice within a day.
5. **A successful file lookup is never repeated. A miss is asked again on a schedule that ends** (1 hour, 6 hours, 1 day, 3 days, 1 week), after which the file is marked "no AniDB record".
6. **A ban reply stops the channel for 24 hours.** Nothing retries it, nothing lifts it but time: not a restart, not a configuration change, not the test button.
7. **Silence and server errors back off exponentially**, and nothing is retried inside a call. A retry is a request.
8. **The limiter's state is persisted** (`anidb_state`) after every change and read before every decision. A state that cannot be stored refuses the request.
9. **Disabled until configured, and one switch turns everything off.** Without a registered client name every call returns `ErrNotConfigured`.
10. **Tests never contact AniDB.** They run against fakes and prove the rules with a fake clock.

## Consequences

- Work is slow by design. A 12-file batch takes about 48 seconds of UDP time; a library of 1,000 anime takes ten days to backfill at the default budget.
- A job that meets a budget or a back-off ends without an error and without its work done. The status endpoint and the job result say why.
- An operator who has been banned waits. There is no "clear the ban" control, on purpose.
- The numbers are stricter than the rules as read, and some of the rules were read second-hand or not at all. If the real limits are stricter still, Kura is wrong in the unsafe direction only where it was not conservative enough; nothing here was validated against AniDB.
- Two Kura processes on one database (the command line beside the server) share the persisted state but are not serialised against each other: a race can put two requests closer than four seconds once.
- The ban length of 24 hours is Kura's choice. AniDB documents none.
