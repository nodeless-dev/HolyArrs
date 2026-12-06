# Release the fork

Update `VERSION` with a `MAJOR.MINOR.PATCH` version. Git tags are prefixed with `v`, while container tags use the plain version.

On GitHub Actions, run **Build and verify** on the release commit with **Package Synology images** and **Push the tested release image to GitHub Container Registry** enabled. Verify the job and check that `ghcr.io/nodeless-dev/holyarrs:<version>` is readable without credentials on amd64 and arm64. Publish the Docker ZIP, the two image TAR files and their SHA-256 files to the release for that commit.

The ZIP can also be generated without a Docker engine.

```sh
python3 deploy/fork-release.py --output /tmp/holyarrs-docker-release
```

The script compiles the interface and both Linux binaries with npm and Go. Use `--built-frontend` only when the interface has already been built from the same commit.

The application checks the [public releases of this fork](https://github.com/nodeless-dev/HolyArrs/releases). By default it selects a stable version. Owners can opt into prerelease notifications in the health settings.
