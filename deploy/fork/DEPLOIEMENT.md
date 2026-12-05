# HolyArrs Compatibility Fork @VERSION@

Le ZIP contient un Dockerfile qui assemble l’image à partir des fichiers Linux fournis. Docker Compose et BuildKit sont nécessaires sur le serveur. Les architectures disponibles sont `linux/amd64` et `linux/arm64`.

Sur le serveur, vérifie le ZIP avec le fichier `.sha256` joint à la release, puis extrais-le. Dans le dossier extrait, `sha256sum -c SHA256SUMS` vérifie les fichiers de déploiement.

## Instance existante

Sauvegarde `/config`. Depuis le dossier extrait, construis l’image locale.

```sh
docker build -t holyarrs-compat:@VERSION@ .
```

Dans ton Compose habituel, remplace l’image du service HolyArrs par `holyarrs-compat:@VERSION@`. Conserve tes volumes, chemins et paramètres. L’image désactive par défaut la mise à jour automatique vers la version officielle. Relance le service avec `docker compose up -d holyarrs` si son nom est `holyarrs`.

## Nouvelle instance

Construis d’abord l’image avec la commande ci-dessus. Dans `compose.yaml`, remplace les chemins d’exemple par tes montages et adapte les paramètres à ton serveur. Lance ensuite `docker compose up -d`. Le Compose fourni reprend celui du projet officiel avec le tag du fork.

## Intégrations

- Ruddarr utilise `/radarr` et `/sonarr` avec leurs clés dédiées dans les réglages API de HolyArrs.
- Streamyfin utilise `/seer` avec la connexion Jellyfin. Quick Connect nécessite son activation sur Jellyfin. Une clé HolyArrs représente son titulaire et doit correspondre au compte Jellyfin lié.
- Si HolyArrs utilise déjà un préfixe comme `/holyarrs`, conserve-le avant ces chemins.

Les [sources de cette version](https://github.com/nodeless-dev/HolyArrs/tree/@VERSION@) sont publiées sur GitHub sous AGPL-3.0.
