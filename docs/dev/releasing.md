# Release the fork

Update `VERSION` with a `MAJOR.MINOR.PATCH` version. Git tags are prefixed with `v`, while container tags use the plain version.

On GitHub Actions, run **Build and verify** on the release commit with **Package Synology images** enabled. Verify the job and download its artifacts. Publish the Docker ZIP, the two image TAR files and their SHA-256 files to the release for that commit.

The ZIP can also be generated without a Docker engine.

```sh
python3 deploy/fork-release.py --output /tmp/holyarrs-docker-release
```

The script compiles the interface and both Linux binaries with npm and Go. Use `--built-frontend` only when the interface has already been built from the same commit.

The application checks the latest public stable [release of this fork](https://github.com/nodeless-dev/HolyArrs/releases).
