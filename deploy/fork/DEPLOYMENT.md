# HolyArrs Compatibility Fork @VERSION@

This release supports Linux amd64 and arm64. Verify the download with the matching SHA-256 file. After extracting the Docker ZIP, run `sha256sum -c SHA256SUMS` to verify its contents.

## Prepare the image

The image for this Compose file is `ghcr.io/nodeless-dev/holyarrs:@VERSION@`. Docker and Synology Container Manager can pull it from the public registry.

For an offline install on Synology, import the release TAR for the NAS processor. The archive uses the same image tag.

To build the image on a Docker server, extract the ZIP and run the following command from the extracted directory.

```sh
docker build -t ghcr.io/nodeless-dev/holyarrs:@VERSION@ .
```

## Upgrade an existing project

Back up the configuration volume. Change the HolyArrs service image to `ghcr.io/nodeless-dev/holyarrs:@VERSION@` and keep the existing volumes, media paths, ports, and environment. Redeploy it from Container Manager, or run `docker compose up -d holyarrs` if the service is named `holyarrs`.

For a new project, use the included `compose.yaml` and set the mount paths for the server before starting it.

The application checks the fork's GitHub releases. To update, change the image tag to the new version and redeploy the service.

See the [client configuration guide](https://github.com/nodeless-dev/HolyArrs/blob/v@VERSION@/docs/reference/old-app-api-clients.md) and the [source for this release](https://github.com/nodeless-dev/HolyArrs/tree/v@VERSION@).
