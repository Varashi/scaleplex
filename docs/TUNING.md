# Tuning

Operator-facing reference for the environment knobs that shape scaleplex
transcode quality and behaviour. All knobs are set on the **worker
DaemonSet** container env unless noted otherwise.

scaleplex ships with sensible defaults — a fresh deployment needs only
the two bootstrap variables in the last section. The tuning knobs below
exist for calibrating against hardware or content that differs from the
reference cluster (3× Intel Arc A310, iHD driver).

## Quality / behaviour tuning

| Env var | Default | Effect | When to tune |
|---|---|---|---|
| `-crf_qp_offset` (encoder argv option, not env) | `6` | Added to Plex's CRF value to land the VAAPI encoder's QP at perceptually-equivalent quality. Plex emits `-crf:0 N`; the fork's VAAPI encoder maps it to `QP = clamp(N + offset, 0, 51)` (patch 0117), then patch 0105 routes QP + `-maxrate` to QVBR. Replaces the retired `HW_QP_CRF_OFFSET` env knob. | Lower it if VAAPI output looks worse than Plex's libx264 at the same CRF. Raise it for lighter bitrates at the cost of quality. Calibrated for iHD on Arc — other GPU generations may want a different offset. |
| `-preset NAME` / `-compression_level N` (encoder argv) | (built-in Arc A310 bench map) | The fork's VAAPI encoder maps a libx264 `-preset` name → `compression_level` (iHD TargetUsage 1–7, where 7 = fastest) at init, unless `-compression_level` is set directly (patch 0118). Baked map: `ultrafast/superfast/veryfast=7/7/6`, `faster/fast/medium=5/4/4`, `slow/slower/veryslow=3/2/1`, unknown→7. Replaces the retired `SCALEPLEX_PRESET_MAP` env knob. | If a particular Plex preset gives unexpected throughput or quality on your GPU, override by injecting `-compression_level N` directly. When Plex omits a preset the encoder keeps the iHD driver's balanced default (~TU 4). |
| `SCALEPLEX_FFMPEG_LOGLEVEL` | `info` | Replaces the `-loglevel` value in Plex's argv (Plex sends `quiet`). `info` is required for the agent's stderr readiness signalling. Set to `debug` to expose per-cycle Phase-4 canThrottle diagnostics (`scaleplex/ct: PUT / avio_read / body`). | Throttle or stream-mapping debugging only. Leave at `info` in production — `debug` is verbose. |
| `SCALEPLEX_SUB_RENDER_HEIGHT` | `1080` | Caps the height at which the unified `inlineass` filter rasterises subtitles (libass for text, `replay_bitmap` for PGS/DVD bitmap). Renders inside the filter at that resolution then VPP-upscales onto the video — no separate pre-render, no FIFO, no `overlay_vaapi`. libass / bitmap render cost scales ~linearly with pixel area, so at 4K the `1080` default cuts in-filter CPU ~4.25× for marginally softer glyph edges. Outputs ≤ the cap are unaffected (native). Tiers: `720` (~9× cheaper, visibly soft), `1080` (~4.25×, clean), `1440` (~2.25×, indistinguishable from native). Set `0` to opt out (native full-res render). | Raise to `1440`/`0` if 4K burned-in subs look too soft on your displays; lower to `720` only under heavy CPU pressure. Passed as `inlineass=…:render_height=N` by the rewriter. |
| `SCALEPLEX_TONEMAP` | `opencl` | Backend for the HDR→SDR tonemap **Plex's argv asked for** — scaleplex never decides whether to tonemap, only how. `opencl` keeps Plex's algorithm-selectable `tonemap_opencl` chain (~15% slower than the fixed curve, still ~10× realtime at 4K HDR→1080p on an Arc A310). `vaapi` collapses it to iHD's fixed BT.2390 EETF `tonemap_vaapi`. | Set to `vaapi` to fall back to the fixed curve (no rebuild) if OpenCL misbehaves on a worker. |
| `SCALEPLEX_TONEMAP_ALGO` | `hable` | Fallback algorithm — one of `hable`, `mobius`, `reinhard`, `bt2390`, `linear`, `gamma`, `clip`. The orthogonal detector (`extractGraphFacts`) captures Plex's algo from any tonemap node it sees (`tonemap_opencl=tonemap=X`, bare `tonemap=X`, …) and hands it to `composeBurn`, so this knob only kicks in when no algo is in the argv at all. No effect under `SCALEPLEX_TONEMAP=vaapi` (fixed curve). | Rarely needs tuning. |

## Backend & scheduling (heterogeneous fleets)

The first two are **worker** env; the last two are **orchestrator** env. On a
homogeneous fleet the defaults reproduce the prior single-backend,
least-loaded behaviour — these only matter when you mix Intel / NVIDIA / CPU
workers or run a non-Intel worker.

| Env var | Where | Default | Effect | When to tune |
|---|---|---|---|---|
| `WORKER_BACKEND` | worker | `auto` | Which transcode backend the worker becomes. `auto` probes hardware: `/dev/nvidia0` → `nvenc`, else a DRM render node (`/dev/dri/renderD*`) → `vaapi`, else `sw`. Pin to `vaapi`, `nvenc` (alias `nvidia`), or `sw` (alias `cpu`) to override the probe. One image carries every runtime; the device grant (`/dev/dri` mount, NVIDIA runtime, or nothing) decides what's actually usable. | Set explicitly only if auto-detect picks wrong, or to force a GPU host into CPU mode for testing. |
| `SCALEPLEX_FORCE_HW` | worker | `1` | Force HW re-acceleration even when Plex emits a software argv (homelab default). `0` honors Plex's HW/SW decision — correct for hetero or CPU-only fleets. Gated by the Plex-Pass check (see HW_PROFILE.md): without a confirmed Pass a forced session falls back to Plex's SW pipeline. | Set `0` on a fleet with CPU-only workers, or where you want strict honor-Plex behaviour. |
| `SCALEPLEX_PREFER_HW` | orchestrator | `1` | Tier HW-capable workers ahead of CPU-only ones (a `sw` worker becomes overflow, not first pick). `0` flattens into one pool ordered purely by `SCALEPLEX_LB_STRATEGY`. | Leave `1` unless you deliberately want CPU workers in the primary rotation. |
| `SCALEPLEX_LB_STRATEGY` | orchestrator | `load` | Within-tier ordering: `load` (lowest GPU-busy / session ratio), `round-robin`, `least-sessions`, or `random`. Workers report backend + load on `/capability`. | `round-robin` / `least-sessions` if `load` telemetry is noisy on your GPUs; `random` for cheap spread. |

## Deployment / bootstrap

| Env var | Default | Effect |
|---|---|---|
| `SCALEPLEX_PMS_BASE_URL` | (required) | Cluster URL of the PMS relay sidecar, e.g. `http://<pms-service>.<namespace>.svc:32499`. The rewriter uses it to retarget `-progressurl`, `-segment_list`, `-canthrottleurl`, and `-manifest_name` away from PMS loopback so worker pods can reach them. |
| `X_PLEX_TOKEN` | (required) | Per-session Plex auth token, appended as a query param to the relay URLs above so the relay can re-issue authenticated PUTs to PMS. Supplied per session by the shim. |
| `SCALEPLEX_PMS_PREFS` | `/config/Library/Application Support/Plex Media Server/Preferences.xml` | **Set on the PMS dockermod / shim**, not the worker. Path the shim reads to detect `myPlexSubscription` (active Plex Pass) and forward it as `SCALEPLEX_PASS_ACTIVE` per session (Pass-gate L2). Override only if your PMS config lives elsewhere. |
| `HW_VAAPI_DRIVER` | `iHD` | libva driver name. `iHD` for Intel Gen9+ / Arc. The VAAPI render node itself is the `/dev/dri/render*` device you mount/grant — there is no env knob for it; the rewriter derives `-init_hw_device` from Plex's argv. |
| `HW_LIBVA_DRIVERS_PATH` | (libva auto-discovers) | Only needed to override the driver search path, e.g. when pointing at a bundled driver cache. |
| `WORKER_MAX_SESSIONS` | `0` (unlimited) | Soft cap on concurrent sessions per worker. At the cap the worker refuses new dispatch so the orchestrator routes elsewhere. |
| `SCALEPLEX_DRAIN_SECONDS` | `10` | **Worker.** On SIGTERM, how long to wait for active sessions before exiting (new sessions are refused immediately). `0` exits at once. Keep it below the pod's `terminationGracePeriodSeconds` / compose `stop_grace_period`. Sessions still running are recovered on another worker by the orchestrator. |
| `SCALEPLEX_RECOVERY_WAIT_SECONDS` | `30` | **Orchestrator.** How long one mid-stream recovery waits for a healthy worker (re-resolving DNS and re-probing meanwhile) before giving up. Covers a worker rollout: replacement scheduled, pre-warmed, probed. Raise it if your workers take longer to become ready. |

## Diagnostics / development

These knobs are **off by default** and exist for developers and for
troubleshooting a specific session. None of them should be set on a
normal production deployment — argv capture in particular writes a
growing corpus of JSON files to shared storage.

| Env var | Where | Default | Effect |
|---|---|---|---|
| `WORKER_DUMP_ARGV` | worker DaemonSet | unset (off) | Set to `1` to capture every dispatched PMS argv. Logs the argv to worker stderr and writes a per-session JSON capture (argv in + rewritten argv + outcome) under `$WORKER_ARGV_CORPUS_DIR`. Only the literal value `1` enables it — `0`/`false`/unset all disable. Use when investigating new PMS argv shapes (HW-decode mode, Plex version bumps). |
| `WORKER_ARGV_CORPUS_DIR` | worker DaemonSet | `/transcode/_argv-corpus` | Target directory for `WORKER_DUMP_ARGV` JSON captures. No effect unless `WORKER_DUMP_ARGV=1`. **Point this at a dedicated persistent volume mounted into the workers only, not under the PMS transcode directory.** The default works, but the LinuxServer.io Plex image recursively chowns Plex's transcoder temp directory (`TranscoderTempDirectory`) on every container start, and PMS waits for it — a corpus of hundreds of thousands of files there delays PMS startup by minutes. PMS background jobs (library scans, media analysis) also go through the transcoder, so the corpus grows even without viewers. The corpus tools (`cmd/argv-extract/sweep.sh`, `cmd/optimize-corpus-gen`) read the directory from a worker pod's environment, so any path works. |
| `SCALEPLEX_DUMP_ARGV` | PMS shim | unset (off) | Set to `1` (or `true`) to make the PMS-side shim log the original Plex transcoder argv before it is handed to the orchestrator. Pairs with `WORKER_DUMP_ARGV` to capture both ends of a session. |
| `SCALEPLEX_DEBUG` | PMS shim | unset (off) | Set to `1` (or `true`) for verbose shim decision logging (dispatch target, fallback reasons). |

For verbose **worker-side** ffmpeg / throttle logging use
`SCALEPLEX_FFMPEG_LOGLEVEL=debug` (see the quality/behaviour table) —
that is the per-cycle Phase-4 canThrottle diagnostic channel.

## Notes

- **No HEVC SW-encode path.** Plex's software encode only ever emits
  h264 / libx264; HEVC encode is gated behind Plex's "enable HW encode"
  server setting. The rewriter's libx265 → hevc_vaapi mapping therefore
  never fires in practice.
- **Encoder choice is Plex-driven.** Plex picks libx264 vs libx265 per
  session from server prefs + client capabilities; the rewriter maps
  1:1 to the VAAPI variant. There is no worker-side encoder override.
- **Removed knobs.** `HW_QP_HDR_SUB_BOOST`, `SCALEPLEX_RC_MODE`,
  `SCALEPLEX_KEEP_COPYTS_HLS_STRIP`, and `SCALEPLEX_INLINEASS_PASSTHROUGH`
  were retired as their behaviour moved into scaleplex-ffmpeg fork
  patches or was found unnecessary. They are no-ops if still set.
