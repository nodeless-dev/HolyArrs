# HolyArrs Compatibility Fork

[![Build](https://github.com/nodeless-dev/HolyArrs/actions/workflows/build.yml/badge.svg)](https://github.com/nodeless-dev/HolyArrs/actions/workflows/build.yml)
[![Latest release](https://img.shields.io/github/v/release/nodeless-dev/HolyArrs)](https://github.com/nodeless-dev/HolyArrs/releases/latest)

An independent, AGPL-licensed fork of [HolyArrs](https://github.com/HolyArrs/HolyArrs) for clients that use the Radarr, Sonarr, Lidarr and Seerr APIs. The fork uses the upstream configuration and database formats.

## Install on Docker or Synology

Download the Docker ZIP or a Synology image archive from the [latest release](https://github.com/nodeless-dev/HolyArrs/releases/latest). Packages are available for Linux amd64 and arm64.

- **Docker** — Extract the ZIP and build the image from the included Dockerfile. For version 2.0.0, use `docker build -t holyarrs-compat:2.0.0 .`.
- **Synology Container Manager** — Import the TAR for the NAS processor before creating or updating the project. Its image tag is already set.
- **Existing installation** — Back up the configuration volume and change only the service's image to the release tag. Keep the existing volumes, ports, and environment. The ZIP includes the upstream example Compose with the fork image reference.

The deployment guide in the ZIP includes the commands and checksum instructions.

## Connect a client

| API | Base URL | Authentication |
| --- | --- | --- |
| Radarr | `https://media.example.com/radarr` | Radarr key in **Settings → API** |
| Sonarr | `https://media.example.com/sonarr` | Sonarr key in **Settings → API** |
| Lidarr | `https://media.example.com/lidarr` | Lidarr key in **Settings → API** |
| Seerr | `https://media.example.com/seer` | Jellyfin sign-in, Quick Connect, or a HolyArrs key for the linked account |

If a deployment has a URL prefix, include it before the API path. Feature coverage varies by API. See the [client configuration guide](docs/reference/old-app-api-clients.md) for supported operations and settings.

## Versions and updates

The fork uses [Semantic Versioning](https://semver.org/). GitHub releases use tags such as `v2.0.0`, and Docker image tags use `2.0.0`. Version 2.0.0 is based on upstream HolyArrs 1.3.27.

HolyArrs checks this fork’s GitHub releases and links to the available download. Apply an update by importing or building the new image and redeploying the existing service.

## Contributing

Use [GitHub Issues](https://github.com/nodeless-dev/HolyArrs/issues) for deployment and compatibility reports. See the [contribution guide](.github/CONTRIBUTING.md) and [security policy](.github/SECURITY.md). Documentation for the upstream application is available at [docs.holyarrs.com](https://docs.holyarrs.com).

## License

The upstream project and fork are distributed under [AGPL-3.0-only](LICENSE). Copyright for the upstream code remains with its authors and contributors.
