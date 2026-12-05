---
title: Contributing
description: Go from a fresh clone to a pull request. Pick an issue, make a small change in the right module and run the checks.
level: Setup
sidebar: { order: 1 }
---

Make one small change in the right place and send it as a pull request.

## Before you start

- Open an issue first, or comment on one that exists. Say what you want to change and why.
- Wait for a reply, so you do not build something that will not be merged.
- Finish [Setup](setup.md) so you can build and run HolyArrs.

Use the [fork’s issues](https://github.com/nodeless-dev/HolyArrs/issues) for Docker, Ruddarr and Streamyfin compatibility. The [HolyArrs Community](https://community.holyarrs.com) covers the official project.

## Send your first pull request

1. Find the module your change belongs in. The names in [Modules](modules.md#find-the-right-module) match folder names, so a wrong Discord alert is a change in `alerts`.
2. Make the change in `app/backend/internal/<module>/` and `app/frontend/src/lib/<module>/`. Keep it to one fix or one feature.
3. Build the web app, then the program, and try the change in the browser. See [Setup](setup.md#build-and-run).
4. Run the checks in [Testing](testing.md#run-the-everyday-checks).

   You should see no failure.

5. If you changed a page, run its end-to-end project, for example `npm --prefix app/frontend run e2e -- --project=movies`.
6. Open the pull request. Link the issue, say what changed and how you tested it, and add or update tests for the change.

Contributions to this fork remain under the [AGPL-3.0 licence](../../LICENSE).

## Choices

### Where a change goes

| Change | Go to |
|---|---|
| A new route | [Modules](modules.md#new-route) |
| A new module | [Modules](modules.md#new-module). Open an issue first |
| A held-back feature | [Setup](setup.md#turn-on-a-held-back-feature) |
| A release | [Releasing](releasing.md). Maintainers only |

### What a good pull request looks like

- Write comments that say why the code does what it does. No roadmap numbers, dates, names or em dashes in comments.
- Leave the app's wording alone unless the issue is about wording.
- Keep released API paths, field names, settings keys, table names and job names as they are. Add, never rename.

## If it does not work

**Symptom.** A structure check fails.
**Cause.** The message names the file and the rule.
**Fix.** Move the code, or pass plain data in from the higher module. See [Modules](modules.md#the-checks).

**Symptom.** The web app looks old.
**Cause.** The program serves the build it embedded.
**Fix.** Build the web app again before the program.

**Symptom.** End-to-end tests cannot start.
**Cause.** The test browser is not installed.
**Fix.** Run `npx --prefix app/frontend playwright install chromium`.

## For experts

<details class="ha-more"><summary>Rules a pull request must keep</summary>

- A module talks to another module only through its service (Go) or its `index.ts` (web). Never through its store or its files.
- SQL lives only in a module's `store*.go` files, over that module's own tables.
- A web part goes in `lib/ui` only when 2 or more modules use it.
- No `util`, `common`, `shared` or `helpers` packages.
- Every outside call goes through `core/outbound`.

Tests check these rules, so a wrong import fails the build. The full list and the check names are in [Modules](modules.md#for-experts).

</details>

## Continuous integration

The fork builds the Docker ZIP, runs the compatibility tests and starts the packaged image on a GitHub runner. CodeQL checks the Go code.

## Related

- [Setup](setup.md)
- [Testing](testing.md)
- [Architecture](architecture.md)
