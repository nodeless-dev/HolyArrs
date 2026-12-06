# HolyArrs Compatibility Fork

[![Build](https://github.com/nodeless-dev/HolyArrs/actions/workflows/build.yml/badge.svg)](https://github.com/nodeless-dev/HolyArrs/actions/workflows/build.yml)
[![Latest release](https://img.shields.io/github/v/release/nodeless-dev/HolyArrs)](https://github.com/nodeless-dev/HolyArrs/releases/latest)

An independent fork of [HolyArrs](https://github.com/HolyArrs/HolyArrs) that extends compatibility with Radarr, Sonarr and Seerr clients, including Ruddarr and Streamyfin. It uses the official HolyArrs configuration, database and media paths.

## Install on Docker or Synology

Download the Docker ZIP from the [latest release](https://github.com/nodeless-dev/HolyArrs/releases/latest). It contains the Compose file, Dockerfile, deployment guide and checksums for Linux amd64 and arm64.

- **New installation** — Extract the ZIP, adjust the host paths in `compose.yaml` and start it with Docker Compose or import it as a project in Synology Container Manager.
- **Existing installation** — For upstream HolyArrs 1.3.27 or this fork's 2.0.0, back up the configuration volume and change the `image` line in your existing Compose file to `ghcr.io/nodeless-dev/holyarrs:2.1.0`. Keep the same volumes, ports and environment.
- **Offline installation** — Build the image from the ZIP or import the Synology TAR for your NAS architecture. Both use the same image tag.

The deployment guide in the ZIP includes the commands and checksum instructions.

Upstream HolyArrs 1.3.28 has database migrations beyond this fork's 2.1.0. Keep installations already migrated to 1.3.28 on their current image.

## Connect a client

| API | Base URL | Authentication |
| --- | --- | --- |
| Radarr | `https://media.example.com/radarr` | Radarr key in **Settings → API** |
| Sonarr | `https://media.example.com/sonarr` | Sonarr key in **Settings → API** |
| Lidarr | `https://media.example.com/lidarr` | Lidarr key in **Settings → API** |
| Seerr | `https://media.example.com/seer` | Supported sign-in methods or a HolyArrs API key for the linked account |

If a deployment has a URL prefix, include it before the API path. Feature coverage varies by API. See the [client configuration guide](docs/reference/old-app-api-clients.md) for supported operations and settings.

## Versions and updates

The fork uses [Semantic Versioning](https://semver.org/) independently of upstream. GitHub tags use `v2.1.0` and container tags use `2.1.0`. See the [changelog](CHANGELOG.md) for changes and the corresponding upstream version.

**Status → Updates** checks this fork's GitHub releases. To update, select the new image tag and redeploy your existing service. See the [update guide](docs/run/updates.md).

## Contributing

Use [GitHub Issues](https://github.com/nodeless-dev/HolyArrs/issues) for deployment and compatibility reports. See the [contribution guide](.github/CONTRIBUTING.md) and [security policy](.github/SECURITY.md). Documentation for the upstream application is available at [docs.holyarrs.com](https://docs.holyarrs.com).

## License

The upstream project and fork are distributed under [AGPL-3.0-only](LICENSE). Copyright for the upstream code remains with its authors and contributors.
