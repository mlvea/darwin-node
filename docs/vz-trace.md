# VZ trace

`--vz-trace-out` writes one JSONL record per Virtualization.framework transition at the `pkg/runtime/vz` boundary. The recorder is off when the flag and `DARWIN_NODE_VZ_TRACE_OUT` are empty.

```
flag   --vz-trace-out=<path>
env    DARWIN_NODE_VZ_TRACE_OUT
mode   0600
```

An explicit flag wins over the environment. The path is opened with `O_EXCL` before a VM is created. If the file cannot be created, `Create` fails. A later write error is discarded so a full disk does not fail `Start` or `Stop`.

## Records

The schema is the hardware JSONL in `pkg/vzcontract/testdata/vz_traces/hw/`. The first line is `kind: meta`, `source: hardware`. Each later line is one of:

- `transition`: `pre_state`, `action`, intermediate states, `post_state`, and callbacks. `state_change` is `StateChangedNotify`. `completion_handler` is appended after the state notifications this process observed.
- `rejected`: the call returned an error. `nserror_domain`, `nserror_code`, optional `name`, and optional `underlying_posix_errno` come from `NSError`. Known errno names are the ones the schema parser accepts.

Every line has `mono_ns`, monotonic nanoseconds since the file was opened.

`Start` is action `start`. `Stop` is action `stop`. A graceful `RequestStop` is action `request_stop`.

`vzcontract.ParseHWTrace` accepts the file when the first record is `meta` and `source` is `hardware` (or `example`). It does not read `mono_ns`. The recorder's `stamp` writes a strictly increasing `mono_ns`, and a hardware check reads that field from the file. `vzcontract.CheckTransitions` replays each transition and rejected line against a `Factory`. Its actions are `start`, `stop`, `pause`, `resume`, and `save`. A `request_stop` transition is outside that set: `doAction` returns `unknown action`. Those lines are best-effort records of `RequestStop`.

## Secrets

The guest agent token is registered with the recorder and replaced with `[redacted]` in every string field. The file does not get a header that contains host configuration.

## What this file does not prove

The callback order relative to the framework completion handler is what this process observed. `observe` appends `completion_handler` after the `state_change` notifications it drained, and it does not set `order` to `kvo_before_stop_completion` or `stop_completion_before_kvo`. A framework that runs the completion handler before KVO will not appear in that order in this file. The hardware procedure compares the recorded sequence with the callbacks from the same run. See [HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md).
