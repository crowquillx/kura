/**
 * Answers of a real server (the synthetic e2e seed and the e2e Torznab fake),
 * captured on 2026-11-30 and trimmed. The indexer address is replaced.
 */
import type { AcquisitionDetail, Explanation, ProfileDefault, SearchResult } from "../api/types";

export const PROFILE_DEFAULT: ProfileDefault = {
  "document": {
    "schema_version": 1,
    "sources": [
      "bd_remux",
      "bd",
      "web_dl",
      "webrip",
      "dvd",
      "tv"
    ],
    "source_strict": false,
    "resolution": {
      "min": 480,
      "max": 1080,
      "preferred": 1080,
      "strict": false
    },
    "video": {
      "prefer_codecs": [
        "HEVC",
        "H.264"
      ],
      "reject_codecs": [],
      "ten_bit": "prefer",
      "hdr": "ignore"
    },
    "audio": {
      "required_languages": [
        "ja"
      ],
      "strict": false,
      "dual_audio": "ignore",
      "dual_audio_strict": false,
      "codec_ranks": [
        "FLAC",
        "Opus",
        "AAC",
        "AC3",
        "EAC3"
      ]
    },
    "subtitles": {
      "required_languages": [
        "en"
      ],
      "strict": false,
      "ass": "prefer",
      "ass_strict": false,
      "reject_signs_only": true
    },
    "groups": {
      "tiers": {
        "bd": [
          [
            "MTBB",
            "smol",
            "Vodes",
            "LYS1TH3A",
            "Arid",
            "Okay-Subs",
            "sam"
          ],
          [
            "Kulot",
            "ZeroBuild",
            "Aergia",
            "Legion",
            "Kametsu",
            "Kaleido-subs"
          ],
          [
            "Beatrice-Raws",
            "Commie",
            "GJM",
            "Doki",
            "Nii-sama",
            "Orphan"
          ],
          [
            "Judas",
            "EMBER",
            "DB",
            "Cleo",
            "Anime Time"
          ]
        ],
        "web": [
          [
            "MTBB",
            "GJM",
            "Kaleido-subs",
            "Commie",
            "Chihiro",
            "Nii-sama",
            "Orphan"
          ],
          [
            "SubsPlease",
            "Erai-raws",
            "ToonsHub",
            "VARYG",
            "Tsundere-Raws"
          ],
          [
            "HorribleSubs",
            "ASW",
            "Judas",
            "EMBER"
          ]
        ]
      },
      "rejected": [
        "DeadFish",
        "AnimeRG",
        "bonkai77",
        "Pantsu"
      ]
    },
    "prefer_higher_version": true,
    "size": {
      "min_mb_per_minute": 0,
      "max_mb_per_minute": 0,
      "min_mb_per_episode": 30,
      "max_mb_per_episode": 12000
    },
    "preferred_indexers": [],
    "preferred_backends": [],
    "batch": "prefer",
    "seadex": "prefer",
    "uncensored": "prefer",
    "cutoff": {
      "source": "bd",
      "resolution": 1080
    },
    "upgrades": {
      "allowed": true,
      "min_increment": 1
    },
    "uncached": "never",
    "comparable_margin": 0
  },
  "schema_version": 1,
  "source_tiers": [
    "bd_remux",
    "bd",
    "web_dl",
    "webrip",
    "dvd",
    "tv",
    "other"
  ]
};

/** `[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv`, 1380 MiB, against the default profile. */
export const EXPLANATION: Explanation = {
  "attrs": {
    "source": {
      "value": "",
      "provenance": ""
    },
    "processing": {
      "value": "",
      "provenance": ""
    },
    "remux": {
      "value": false,
      "provenance": ""
    },
    "resolution": {
      "value": 1080,
      "provenance": "parsed",
      "source": "release name"
    },
    "video_codec": {
      "value": "",
      "provenance": ""
    },
    "bit_depth": {
      "value": 0,
      "provenance": ""
    },
    "hdr": {
      "value": null,
      "provenance": ""
    },
    "audio_codec": {
      "value": "",
      "provenance": ""
    },
    "audio_channels": {
      "value": "",
      "provenance": ""
    },
    "audio_languages": {
      "value": [
        "ja"
      ],
      "provenance": "inferred",
      "source": "the name states no audio language; anime releases default to Japanese"
    },
    "dual_audio": {
      "value": false,
      "provenance": ""
    },
    "dub_only": {
      "value": false,
      "provenance": ""
    },
    "subtitle_languages": {
      "value": null,
      "provenance": ""
    },
    "subtitle_format": {
      "value": "",
      "provenance": ""
    },
    "signs_only": {
      "value": false,
      "provenance": ""
    },
    "group": {
      "value": "SubsPlease",
      "provenance": "parsed",
      "source": "release name"
    },
    "version": {
      "value": 0,
      "provenance": ""
    },
    "batch": {
      "value": false,
      "provenance": ""
    },
    "complete": {
      "value": false,
      "provenance": ""
    },
    "uncensored": {
      "value": false,
      "provenance": ""
    }
  },
  "decision": {
    "accepted": true,
    "rejections": [],
    "score": 100500,
    "contributions": [
      {
        "rule": "source_tier",
        "points": 0,
        "attr": "source",
        "provenance": "",
        "band": "source",
        "note": "unknown source: no points"
      },
      {
        "rule": "resolution_preferred",
        "points": 100000,
        "attr": "resolution",
        "provenance": "parsed",
        "band": "resolution"
      },
      {
        "rule": "group_unlisted",
        "points": 0,
        "attr": "group",
        "provenance": "parsed",
        "band": "group",
        "note": "the group has no tier for source class other"
      },
      {
        "rule": "audio_languages",
        "points": 500,
        "attr": "audio_language",
        "provenance": "inferred",
        "band": "preference",
        "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
      },
      {
        "rule": "subtitle_languages",
        "points": 0,
        "attr": "subtitle_language",
        "provenance": "",
        "band": "preference",
        "note": "unknown: not counted as satisfying the requirement"
      }
    ],
    "meets_cutoff": false
  },
  "parsed": null,
  "profile": {
    "id": 1,
    "name": "Default"
  },
  "source_class": "other",
  "source_tier": "",
  "title": "[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv"
};

/** A search for Naruto (AniDB 239) episode 5: the plan's choice, an accepted release, a rejected one, and one for the sequel. */
export const SEARCH: SearchResult = {
  "aid": 239,
  "candidates": [
    {
      "attrs": {
        "source": {
          "value": "bd",
          "provenance": "parsed",
          "source": "release name"
        },
        "processing": {
          "value": "encode",
          "provenance": "inferred",
          "source": "a BD release that is not marked as a remux"
        },
        "remux": {
          "value": false,
          "provenance": ""
        },
        "resolution": {
          "value": 1080,
          "provenance": "parsed",
          "source": "release name"
        },
        "video_codec": {
          "value": "HEVC",
          "provenance": "parsed",
          "source": "release name"
        },
        "bit_depth": {
          "value": 0,
          "provenance": ""
        },
        "hdr": {
          "value": null,
          "provenance": ""
        },
        "audio_codec": {
          "value": "FLAC",
          "provenance": "parsed",
          "source": "release name"
        },
        "audio_channels": {
          "value": "",
          "provenance": ""
        },
        "audio_languages": {
          "value": [
            "ja"
          ],
          "provenance": "inferred",
          "source": "the name states no audio language; anime releases default to Japanese"
        },
        "dual_audio": {
          "value": false,
          "provenance": ""
        },
        "dub_only": {
          "value": false,
          "provenance": ""
        },
        "subtitle_languages": {
          "value": null,
          "provenance": ""
        },
        "subtitle_format": {
          "value": "",
          "provenance": ""
        },
        "signs_only": {
          "value": false,
          "provenance": ""
        },
        "group": {
          "value": "MTBB",
          "provenance": "parsed",
          "source": "release name"
        },
        "version": {
          "value": 0,
          "provenance": ""
        },
        "batch": {
          "value": false,
          "provenance": ""
        },
        "complete": {
          "value": false,
          "provenance": ""
        },
        "uncensored": {
          "value": false,
          "provenance": ""
        }
      },
      "chosen": true,
      "confidence": 0.8,
      "coverage": [
        {
          "aid": 239,
          "kind": "R",
          "number": 5
        }
      ],
      "decision": {
        "accepted": true,
        "rejections": [],
        "score": 5142500,
        "contributions": [
          {
            "rule": "source_tier:bd",
            "points": 5000000,
            "attr": "source",
            "provenance": "parsed",
            "band": "source"
          },
          {
            "rule": "resolution_preferred",
            "points": 100000,
            "attr": "resolution",
            "provenance": "parsed",
            "band": "resolution"
          },
          {
            "rule": "group_tier:bd:1",
            "points": 40000,
            "attr": "group",
            "provenance": "parsed",
            "band": "group"
          },
          {
            "rule": "video_codec:HEVC",
            "points": 1000,
            "attr": "video_codec",
            "provenance": "parsed",
            "band": "preference"
          },
          {
            "rule": "audio_languages",
            "points": 500,
            "attr": "audio_language",
            "provenance": "inferred",
            "band": "preference",
            "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
          },
          {
            "rule": "audio_codec:FLAC",
            "points": 1000,
            "attr": "audio_codec",
            "provenance": "parsed",
            "band": "preference"
          },
          {
            "rule": "subtitle_languages",
            "points": 0,
            "attr": "subtitle_language",
            "provenance": "",
            "band": "preference",
            "note": "unknown: not counted as satisfying the requirement"
          }
        ],
        "meets_cutoff": true
      },
      "files": 1,
      "flags": [
        "chosen"
      ],
      "indexer": "Fake",
      "indexer_id": "1",
      "info_hash": "00000000000000000000000000000000000000a1",
      "info_url": "https://indexer.example/view/00000000000000000000000000000000000000a1",
      "key": "btih:00000000000000000000000000000000000000a1",
      "leechers": 1,
      "protocol": "torrent",
      "published_at": "2025-10-27T03:52:23Z",
      "queries": [
        "Naruto",
        "Naruto 005",
        "Naruto BD"
      ],
      "resolution": {
        "coverage": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "confidence": 0.8,
        "aid": 239,
        "off_target": false,
        "coverage_assumed": false,
        "summary": "aid 239 ep 5: one name, and the search that found the release names the same anime (release_numbering 05) \u2192 0.80"
      },
      "seeders": 41,
      "size": 1488977920,
      "source_ids": null,
      "title": "[MTBB] Naruto - 005 [BD 1080p HEVC FLAC] [1A2B3C4D].mkv",
      "verdict": {
        "action": "grab",
        "reason": "covers 1 wanted episode(s) the library lacks",
        "grab": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "upgrade": [],
        "needless": []
      }
    },
    {
      "attrs": {
        "source": {
          "value": "",
          "provenance": ""
        },
        "processing": {
          "value": "",
          "provenance": ""
        },
        "remux": {
          "value": false,
          "provenance": ""
        },
        "resolution": {
          "value": 1080,
          "provenance": "parsed",
          "source": "release name"
        },
        "video_codec": {
          "value": "",
          "provenance": ""
        },
        "bit_depth": {
          "value": 0,
          "provenance": ""
        },
        "hdr": {
          "value": null,
          "provenance": ""
        },
        "audio_codec": {
          "value": "",
          "provenance": ""
        },
        "audio_channels": {
          "value": "",
          "provenance": ""
        },
        "audio_languages": {
          "value": [
            "ja"
          ],
          "provenance": "inferred",
          "source": "the name states no audio language; anime releases default to Japanese"
        },
        "dual_audio": {
          "value": false,
          "provenance": ""
        },
        "dub_only": {
          "value": false,
          "provenance": ""
        },
        "subtitle_languages": {
          "value": null,
          "provenance": ""
        },
        "subtitle_format": {
          "value": "",
          "provenance": ""
        },
        "signs_only": {
          "value": false,
          "provenance": ""
        },
        "group": {
          "value": "SubsPlease",
          "provenance": "parsed",
          "source": "release name"
        },
        "version": {
          "value": 0,
          "provenance": ""
        },
        "batch": {
          "value": false,
          "provenance": ""
        },
        "complete": {
          "value": false,
          "provenance": ""
        },
        "uncensored": {
          "value": false,
          "provenance": ""
        }
      },
      "chosen": false,
      "confidence": 0.8,
      "coverage": [
        {
          "aid": 239,
          "kind": "R",
          "number": 5
        }
      ],
      "decision": {
        "accepted": true,
        "rejections": [],
        "score": 100500,
        "contributions": [
          {
            "rule": "source_tier",
            "points": 0,
            "attr": "source",
            "provenance": "",
            "band": "source",
            "note": "unknown source: no points"
          },
          {
            "rule": "resolution_preferred",
            "points": 100000,
            "attr": "resolution",
            "provenance": "parsed",
            "band": "resolution"
          },
          {
            "rule": "group_unlisted",
            "points": 0,
            "attr": "group",
            "provenance": "parsed",
            "band": "group",
            "note": "the group has no tier for source class other"
          },
          {
            "rule": "audio_languages",
            "points": 500,
            "attr": "audio_language",
            "provenance": "inferred",
            "band": "preference",
            "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
          },
          {
            "rule": "subtitle_languages",
            "points": 0,
            "attr": "subtitle_language",
            "provenance": "",
            "band": "preference",
            "note": "unknown: not counted as satisfying the requirement"
          }
        ],
        "meets_cutoff": false
      },
      "files": 1,
      "flags": [],
      "indexer": "Fake",
      "indexer_id": "1",
      "info_hash": "00000000000000000000000000000000000000a2",
      "info_url": "https://indexer.example/view/00000000000000000000000000000000000000a2",
      "key": "btih:00000000000000000000000000000000000000a2",
      "leechers": 1,
      "protocol": "torrent",
      "published_at": "2026-11-28T03:52:23Z",
      "queries": [
        "Naruto",
        "Naruto 005"
      ],
      "resolution": {
        "coverage": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "confidence": 0.8,
        "aid": 239,
        "off_target": false,
        "coverage_assumed": false,
        "summary": "aid 239 ep 5: one name, and the search that found the release names the same anime (release_numbering 05) \u2192 0.80"
      },
      "seeders": 212,
      "size": 1447034880,
      "source_ids": null,
      "title": "[SubsPlease] Naruto - 005 (1080p) [8C5B2A1F].mkv",
      "verdict": {
        "action": "grab",
        "reason": "covers 1 wanted episode(s) the library lacks",
        "grab": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "upgrade": [],
        "needless": []
      }
    },
    {
      "attrs": {
        "source": {
          "value": "bd",
          "provenance": "parsed",
          "source": "release name"
        },
        "processing": {
          "value": "encode",
          "provenance": "inferred",
          "source": "a BD release that is not marked as a remux"
        },
        "remux": {
          "value": false,
          "provenance": ""
        },
        "resolution": {
          "value": 720,
          "provenance": "parsed",
          "source": "release name"
        },
        "video_codec": {
          "value": "",
          "provenance": ""
        },
        "bit_depth": {
          "value": 0,
          "provenance": ""
        },
        "hdr": {
          "value": null,
          "provenance": ""
        },
        "audio_codec": {
          "value": "AAC",
          "provenance": "parsed",
          "source": "release name"
        },
        "audio_channels": {
          "value": "",
          "provenance": ""
        },
        "audio_languages": {
          "value": [
            "ja"
          ],
          "provenance": "inferred",
          "source": "the name states no audio language; anime releases default to Japanese"
        },
        "dual_audio": {
          "value": false,
          "provenance": ""
        },
        "dub_only": {
          "value": false,
          "provenance": ""
        },
        "subtitle_languages": {
          "value": null,
          "provenance": ""
        },
        "subtitle_format": {
          "value": "",
          "provenance": ""
        },
        "signs_only": {
          "value": false,
          "provenance": ""
        },
        "group": {
          "value": "DeadFish",
          "provenance": "parsed",
          "source": "release name"
        },
        "version": {
          "value": 0,
          "provenance": ""
        },
        "batch": {
          "value": false,
          "provenance": ""
        },
        "complete": {
          "value": false,
          "provenance": ""
        },
        "uncensored": {
          "value": false,
          "provenance": ""
        }
      },
      "chosen": false,
      "confidence": 0.8,
      "coverage": [
        {
          "aid": 239,
          "kind": "R",
          "number": 5
        }
      ],
      "decision": {
        "accepted": false,
        "rejections": [
          {
            "code": "group_rejected",
            "detail": "group DeadFish is on the profile's rejected list",
            "attr": "group",
            "provenance": "parsed"
          }
        ],
        "score": 5051300,
        "contributions": [
          {
            "rule": "source_tier:bd",
            "points": 5000000,
            "attr": "source",
            "provenance": "parsed",
            "band": "source"
          },
          {
            "rule": "resolution_allowed",
            "points": 50000,
            "attr": "resolution",
            "provenance": "parsed",
            "band": "resolution",
            "note": "720p is allowed; 1080p is preferred"
          },
          {
            "rule": "group_unlisted",
            "points": 0,
            "attr": "group",
            "provenance": "parsed",
            "band": "group",
            "note": "the group has no tier for source class bd"
          },
          {
            "rule": "audio_languages",
            "points": 500,
            "attr": "audio_language",
            "provenance": "inferred",
            "band": "preference",
            "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
          },
          {
            "rule": "audio_codec:AAC",
            "points": 800,
            "attr": "audio_codec",
            "provenance": "parsed",
            "band": "preference"
          },
          {
            "rule": "subtitle_languages",
            "points": 0,
            "attr": "subtitle_language",
            "provenance": "",
            "band": "preference",
            "note": "unknown: not counted as satisfying the requirement"
          }
        ],
        "meets_cutoff": false
      },
      "files": 1,
      "flags": [],
      "indexer": "Fake",
      "indexer_id": "1",
      "info_hash": "00000000000000000000000000000000000000a4",
      "info_url": "https://indexer.example/view/00000000000000000000000000000000000000a4",
      "key": "btih:00000000000000000000000000000000000000a4",
      "leechers": 1,
      "protocol": "torrent",
      "published_at": "2018-12-23T03:52:23Z",
      "queries": [
        "Naruto",
        "Naruto 005",
        "Naruto BD"
      ],
      "resolution": {
        "coverage": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "confidence": 0.8,
        "aid": 239,
        "off_target": false,
        "coverage_assumed": false,
        "summary": "aid 239 ep 5: one name, and the search that found the release names the same anime (release_numbering 05) \u2192 0.80"
      },
      "seeders": 3,
      "size": 262144000,
      "source_ids": null,
      "title": "[DeadFish] Naruto - 005 [BD][720p][AAC].mp4",
      "verdict": {
        "action": "skip",
        "reason": "rejected: group_rejected",
        "grab": [],
        "upgrade": [],
        "needless": []
      }
    },
    {
      "attrs": {
        "source": {
          "value": "",
          "provenance": ""
        },
        "processing": {
          "value": "",
          "provenance": ""
        },
        "remux": {
          "value": false,
          "provenance": ""
        },
        "resolution": {
          "value": 1080,
          "provenance": "parsed",
          "source": "release name"
        },
        "video_codec": {
          "value": "",
          "provenance": ""
        },
        "bit_depth": {
          "value": 0,
          "provenance": ""
        },
        "hdr": {
          "value": null,
          "provenance": ""
        },
        "audio_codec": {
          "value": "",
          "provenance": ""
        },
        "audio_channels": {
          "value": "",
          "provenance": ""
        },
        "audio_languages": {
          "value": [
            "ja"
          ],
          "provenance": "inferred",
          "source": "the name states no audio language; anime releases default to Japanese"
        },
        "dual_audio": {
          "value": false,
          "provenance": ""
        },
        "dub_only": {
          "value": false,
          "provenance": ""
        },
        "subtitle_languages": {
          "value": null,
          "provenance": ""
        },
        "subtitle_format": {
          "value": "",
          "provenance": ""
        },
        "signs_only": {
          "value": false,
          "provenance": ""
        },
        "group": {
          "value": "SubsPlease",
          "provenance": "parsed",
          "source": "release name"
        },
        "version": {
          "value": 0,
          "provenance": ""
        },
        "batch": {
          "value": false,
          "provenance": ""
        },
        "complete": {
          "value": false,
          "provenance": ""
        },
        "uncensored": {
          "value": false,
          "provenance": ""
        }
      },
      "chosen": false,
      "confidence": 0.6,
      "coverage": [
        {
          "aid": 4880,
          "kind": "R",
          "number": 5
        }
      ],
      "decision": {
        "accepted": false,
        "rejections": [
          {
            "code": "not_grabbable",
            "detail": "the episode coverage is a guess (confidence 0.60, below 0.70); a person can grab it from an interactive search"
          },
          {
            "code": "off_target",
            "detail": "the release resolves to another anime than the one searched"
          }
        ],
        "score": 100500,
        "contributions": [
          {
            "rule": "source_tier",
            "points": 0,
            "attr": "source",
            "provenance": "",
            "band": "source",
            "note": "unknown source: no points"
          },
          {
            "rule": "resolution_preferred",
            "points": 100000,
            "attr": "resolution",
            "provenance": "parsed",
            "band": "resolution"
          },
          {
            "rule": "group_unlisted",
            "points": 0,
            "attr": "group",
            "provenance": "parsed",
            "band": "group",
            "note": "the group has no tier for source class other"
          },
          {
            "rule": "audio_languages",
            "points": 500,
            "attr": "audio_language",
            "provenance": "inferred",
            "band": "preference",
            "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
          },
          {
            "rule": "subtitle_languages",
            "points": 0,
            "attr": "subtitle_language",
            "provenance": "",
            "band": "preference",
            "note": "unknown: not counted as satisfying the requirement"
          }
        ],
        "meets_cutoff": false
      },
      "files": 1,
      "flags": [
        "off_target",
        "low_confidence"
      ],
      "indexer": "Fake",
      "indexer_id": "1",
      "info_hash": "00000000000000000000000000000000000000a6",
      "info_url": "https://indexer.example/view/00000000000000000000000000000000000000a6",
      "key": "btih:00000000000000000000000000000000000000a6",
      "leechers": 1,
      "protocol": "torrent",
      "published_at": "2026-11-21T03:52:23Z",
      "queries": [
        "Naruto",
        "Naruto 005"
      ],
      "resolution": {
        "coverage": [
          {
            "aid": 4880,
            "kind": "R",
            "number": 5
          }
        ],
        "confidence": 0.6,
        "aid": 4880,
        "off_target": true,
        "coverage_assumed": false,
        "summary": "aid 4880 ep 5: one name only (release_numbering 05) \u2192 0.70, minus 0.10 because the best mapping segment used is rated \"default\" \u2192 0.60"
      },
      "seeders": 88,
      "size": 1457520640,
      "source_ids": null,
      "title": "[SubsPlease] Naruto Shippuuden - 005 (1080p) [0F0F0F0F].mkv",
      "verdict": {
        "action": "skip",
        "reason": "rejected: not_grabbable",
        "grab": [],
        "upgrade": [],
        "needless": []
      }
    }
  ],
  "expires_in_seconds": 900,
  "failures": [],
  "plan": {
    "chosen": [
      {
        "index": 0,
        "key": "btih:00000000000000000000000000000000000000a1",
        "covers": [
          {
            "aid": 239,
            "kind": "R",
            "number": 5
          }
        ],
        "needless": [],
        "action": "grab",
        "cost": 10,
        "alternatives": [
          1
        ],
        "reason": "grab episode(s) 5 at score 5142500, cost 10"
      }
    ],
    "uncovered": [],
    "explanation": [
      "chose \"[MTBB] Naruto - 005 [BD 1080p HEVC FLAC] [1A2B3C4D].mkv\": grab episode(s) 5 at score 5142500, cost 10",
      "did not choose \"[SubsPlease] Naruto - 005 (1080p) [8C5B2A1F].mkv\": cost 10 for 1 useful episode(s); its score 100500 is more than 10000 below the best release for 1 of them"
    ]
  },
  "queries": [
    {
      "text": "Naruto",
      "type": "search",
      "why": "title"
    },
    {
      "text": "Naruto 005",
      "type": "search",
      "why": "episode"
    },
    {
      "text": "Naruto S01E05",
      "type": "tvsearch",
      "season": 1,
      "episode": 5,
      "why": "season_episode"
    },
    {
      "text": "Naruto Batch",
      "type": "search",
      "why": "batch"
    },
    {
      "text": "Naruto BD",
      "type": "search",
      "why": "batch"
    },
    {
      "text": "Naruto S01",
      "type": "search",
      "why": "batch"
    }
  ],
  "seadex": {
    "used": false,
    "listed": false
  },
  "search_id": "e6ab3d76b74f47dd41c7270b",
  "wanted": [
    {
      "aid": 239,
      "kind": "R",
      "number": 5
    }
  ]
};

/** A grabbed release with no backend to send it to. */
export const ACQUISITION: AcquisitionDetail = {
  "action": "manual",
  "aid": 239,
  "anime_title": "Naruto",
  "assets": [],
  "backend_id": null,
  "candidate_index": 0,
  "candidates": [
    {
      "attrs": null,
      "confidence": 0.8,
      "coverage": [
        {
          "aid": 239,
          "kind": "R",
          "number": 5
        }
      ],
      "current": true,
      "decision": {
        "accepted": true,
        "rejections": [],
        "score": 5142500,
        "contributions": [
          {
            "rule": "source_tier:bd",
            "points": 5000000,
            "attr": "source",
            "provenance": "parsed",
            "band": "source"
          },
          {
            "rule": "resolution_preferred",
            "points": 100000,
            "attr": "resolution",
            "provenance": "parsed",
            "band": "resolution"
          },
          {
            "rule": "group_tier:bd:1",
            "points": 40000,
            "attr": "group",
            "provenance": "parsed",
            "band": "group"
          },
          {
            "rule": "video_codec:HEVC",
            "points": 1000,
            "attr": "video_codec",
            "provenance": "parsed",
            "band": "preference"
          },
          {
            "rule": "audio_languages",
            "points": 500,
            "attr": "audio_language",
            "provenance": "inferred",
            "band": "preference",
            "note": "inferred, not stated: scored at half and not counted as satisfying the requirement"
          },
          {
            "rule": "audio_codec:FLAC",
            "points": 1000,
            "attr": "audio_codec",
            "provenance": "parsed",
            "band": "preference"
          },
          {
            "rule": "subtitle_languages",
            "points": 0,
            "attr": "subtitle_language",
            "provenance": "",
            "band": "preference",
            "note": "unknown: not counted as satisfying the requirement"
          }
        ],
        "meets_cutoff": true
      },
      "index": 0,
      "indexer": "Fake",
      "info_hash": "00000000000000000000000000000000000000a1",
      "info_url": "https://indexer.example/view/00000000000000000000000000000000000000a1",
      "protocol": "torrent",
      "score": 5142500,
      "seadex": "",
      "size": 1488977920,
      "title": "[MTBB] Naruto - 005 [BD 1080p HEVC FLAC] [1A2B3C4D].mkv"
    }
  ],
  "candidates_total": 1,
  "content_path": "",
  "created_at": "2026-12-01T03:52:42.553Z",
  "episodes": [
    {
      "aid": 239,
      "in_flight": false,
      "kind": "R",
      "number": 5
    }
  ],
  "history": [
    {
      "cause": "grabbed by a person",
      "detail": {
        "action": "manual",
        "candidates": 1,
        "episodes": 1,
        "score": 5142500
      },
      "from": "",
      "id": 1,
      "to": "pending",
      "ts": "2026-12-01T03:52:42.553Z"
    },
    {
      "cause": "started",
      "detail": {},
      "from": "pending",
      "id": 2,
      "to": "searching",
      "ts": "2026-12-01T03:52:42.554Z"
    },
    {
      "cause": "no_backend",
      "detail": {
        "error": "no enabled backend accepts torrent"
      },
      "from": "searching",
      "id": 3,
      "to": "failed",
      "ts": "2026-12-01T03:52:42.555Z"
    }
  ],
  "id": 1,
  "import_step": "",
  "in_flight": false,
  "info_hash": "00000000000000000000000000000000000000a1",
  "job_id": "",
  "last_error": "no_backend: no enabled backend accepts torrent",
  "missing_checks": 0,
  "monitor_id": null,
  "ownership": "managed",
  "profile_id": 1,
  "protocol": "torrent",
  "resume_state": "",
  "score": 5142500,
  "state": "failed",
  "title": "[MTBB] Naruto - 005 [BD 1080p HEVC FLAC] [1A2B3C4D].mkv",
  "updated_at": "2026-12-01T03:52:42.555Z"
};
