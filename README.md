# HolyArrs Compatibility Fork

Ce fork indépendant de [HolyArrs](https://github.com/HolyArrs/HolyArrs) étend la compatibilité avec Ruddarr et Streamyfin. Il conserve le format de configuration et la base de données du projet d’origine.

| Client | Adresse sur le serveur HolyArrs | Identifiant |
| --- | --- | --- |
| Ruddarr — Sonarr | `https://ton-serveur/sonarr` | Clé Sonarr dans **Réglages → API** |
| Ruddarr — Radarr | `https://ton-serveur/radarr` | Clé Radarr dans **Réglages → API** |
| Streamyfin — Seerr | `https://ton-serveur/seer` | Compte Jellyfin, Quick Connect ou clé HolyArrs de ton propre compte relié |

Si ton instance utilise un préfixe d’URL comme `/holyarrs`, conserve-le avant ces chemins. Active la connexion Jellyfin dans HolyArrs pour utiliser le mot de passe ou Quick Connect.

La compatibilité couvre les profils de qualité et les fichiers dans Ruddarr, ainsi que la découverte et les demandes dans Streamyfin. L’import manuel côté Ruddarr reprend l’action **Review** de HolyArrs pour une vidéo liée à un seul film ou épisode. Les packs et appariements multiples se traitent dans HolyArrs.

## Versions et Docker

Les versions du fork utilisent le format `<version HolyArrs>-compat.<révision>`. `1.3.27-compat.1` est la première révision du fork basée sur HolyArrs 1.3.27. Les images du fork portent un nom et un tag distincts.

Pour migrer une installation Docker, sauvegarde ton volume de configuration et conserve ses montages, ses chemins médias et les variables de ton service actuel. Utilise l’image du fork et ajoute `HOLYARRS_UPDATES=off` pour conserver ce binaire lors des mises à jour. Télécharge le ZIP de la [dernière release](https://github.com/nodeless-dev/HolyArrs/releases/latest). Il contient le Dockerfile, le fichier Compose et les binaires Linux amd64 et arm64.

Pour une image reconstruite depuis les sources sur ton serveur Docker :

```sh
docker build -f deploy/Dockerfile --build-arg VERSION="$(cat VERSION)" -t holyarrs-compat:"$(cat VERSION)" .
```

[Configuration des clients](docs/reference/old-app-api-clients.md) · [Documentation HolyArrs officielle](https://docs.holyarrs.com) · [Projet d’origine et contributeurs](https://github.com/HolyArrs/HolyArrs)

## Licence

Le projet d’origine et les modifications de ce fork sont sous **AGPL-3.0-only**. Les auteurs et contributeurs de HolyArrs conservent leurs droits respectifs sur le code d’origine. Le texte de la licence figure dans [LICENSE](LICENSE).
