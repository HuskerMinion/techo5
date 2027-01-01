## What this changes



## Tested on

Which device, which generation, and what you saw. "Not tested on hardware" is a fine answer — say so
rather than leaving it to be guessed.

## Before you open it

- [ ] Every device build still passes: `go test ./...`, then `go test -tags <tags> ./...` with `dot`,
      `dot,donut`, `dot,cannoli`, `dot,cannoli,brownie`, `dot,cannoli,brownie,laser`, `dot,cannoli,churro`,
      `dot,lidar`, `dot,iris`, `spot` and `panel` (from `echod/`).
- [ ] Nothing personal in the diff: no serial numbers, MAC addresses, local IP addresses, Wi-Fi
      names, or people's and room names. This repository is public and the devices sit in people's
      houses, so test data is made up.
- [ ] No AI attribution in the commits: no `Co-Authored-By:` trailer naming an assistant, and no
      "generated with" line. Use whatever tools you like — the commit goes out under your name.
- [ ] US spelling in prose, comments and identifiers: color, behavior, center, gray.
