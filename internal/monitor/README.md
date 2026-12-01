# internal/monitor

Decides which episodes of a monitored anime are wanted. A pure function of the mode, the episode counts the datasets know and what the library holds; it searches and grabs nothing.

| Mode | Wanted |
|---|---|
| `all` | Every regular and special episode the library lacks, and upgrades of what it has |
| `future` | Regular episodes numbered above the count known when the monitor was created |
| `missing` | Regular episodes the library lacks; no upgrades |
| `existing_upgrades` | Only upgrades of episodes the library has |
| `selected` | The listed episodes, missing or upgradable |
| `specials` | Special episodes, missing or upgradable |
| `none` | Nothing |

An episode the library has is wanted as an upgrade only when it is below the profile's cutoff and no person pinned an asset to it. An episode with an acquisition under way stays in the list, marked `in_flight`, and `Grabbable` leaves it out.

Episode counts come from `domain.AnimeRecord.Last`. An anime whose count the datasets do not know has no missing episodes to want.

`Interval` adds a jitter of up to a tenth of the search interval, fixed per monitor. `Due` is the floor between two searches of one monitor.

## Limits

- Credits, trailers, parodies and other kinds are never wanted.
- `future` compares episode numbers, not air dates: the datasets carry no dates.
- A monitor is per AniDB anime. There is no franchise monitor.
