# diago

[github.com/emiago/diago](https://github.com/emiago/diago) v0.32.0, Mozilla Public License 2.0
(`LICENSE.txt`). Two files are changed, `media/media_session.go` and `media/rtp_session.go`. The rest is upstream's. The tests,
the test helpers, the examples and upstream's own README files are left out.

## Why it is here

An encrypted call that sends audio before it's answered was dropped at the answer (#1405). Upstream
fixed that later. The changes to encrypted calls:

- `Fork()` keeps the call's keys, as upstream does now.
- `LocalSDP()` sends the key we already use instead of making a new one, as upstream does now.
- `RemoteSDP()` drops the keys when the other side answers without encryption, and refuses an
  encrypted answer that has no key.
- `RemoteSDP()` keeps the other side's key as it is when the same one comes again. A new start would
  break the sound on calls longer than about 20 minutes.

One change is to every call. After audio before the answer, or a refresh during the call, the device sent
no more RTCP reports: stopping the old sender left the connection's time limit expired for the new one. The
log said "RTP session RTCP writer stopped with error". `startMonitor()` clears it, as upstream does now.

The newer diago adds about 1.8 MB to the daemon. Our tests also found a data race in it during early
media.

## Updating

Once a newer diago works for us, delete this directory and its `replace` line in `echod/go.mod`, and
change `NOTICE`. The tests in `early_srtp_test.go` and `rtcp_update_test.go` in `internal/feature/phone` have to pass.
