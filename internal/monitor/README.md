# internal/monitor

Decides which episodes of a monitored anime are wanted. A pure function of the mode, the episode counts the datasets and the metadata know, the air dates the metadata gives, the time it is asked for (passed in: the package reads no clock) and what the library holds; it searches and grabs nothing.

| Mode | Wanted |
|---|---|
| `all` | Every regular and special episode the library lacks, and upgrades of what it has |
| `future` | Regular episodes that air at or after the monitor was created (by air date when the episode has one, else numbered above the count known at creation) |
| `missing` | Regular episodes the library lacks; no upgrades |
| `existing_upgrades` | Only upgrades of episodes the library has |
| `selected` | The listed episodes, missing or upgradable |
| `specials` | Special episodes, missing or upgradable |
| `none` | Nothing |

An episode the library has is wanted as an upgrade only when it is below the profile's cutoff and no person pinned an asset to it. An episode with an acquisition under way stays in the list, marked `in_flight`, and `Grabbable` leaves it out.

## Episodes and air dates

The episodes run to the highest number either the datasets (`domain.AnimeRecord.Last`) or the metadata (`Input.Schedule`) know. An anime neither knows a count of has no missing episodes to want.

`Input.Schedule` lists what stored metadata says about each episode: an exact air time, an air day (`Day`: only the date is known, and the episode counts as aired at the end of that day, UTC), or only that it has aired (`Aired`). With `Input.Now` set, an episode the library lacks is wanted as missing only once it has aired and `Input.AirDelay` has passed since. An episode without a date counts as aired when

- nothing about its kind is dated (the behaviour before air dates were read),
- a later episode has aired, or
- it follows the last aired episode and the anime has finished (`Schedule.Finished`), or the last dated episode aired more than `StaleAfter` (14 days) ago.

It waits while an earlier episode is still to air. Upgrades are never held back by dates. With `Now` zero, dates are ignored.

`AirSearchAt` says when a monitor should be searched because an episode it covers became wanted by air date: at air time plus delay, then at the steps of `AirBackoff` (1, 3, 8 and 24 hours later), the earliest such moment after the monitor's last search and within a horizon. An episode held at the cutoff does not count.

`Interval` adds a jitter of up to a tenth of the search interval, fixed per monitor. `Due` is the floor between two searches of one monitor.

## Limits

- Credits, trailers, parodies and other kinds are never wanted.
- An air day is read as a UTC day; a broadcaster's local date is at most a day off, so the end of the UTC day is late, never early, for Japanese broadcasts.
- A monitor is per AniDB anime. There is no franchise monitor.
