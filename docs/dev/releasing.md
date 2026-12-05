# Publier une version du fork

La version suit le format `<version HolyArrs>-compat.<révision>`. Mets à jour `VERSION`, vérifie les tests et prépare les fichiers de déploiement.

```sh
python3 deploy/fork-release.py --output /tmp/holyarrs-docker-release
```

Le script compile l’interface et les binaires Linux amd64 et arm64 avec npm et Go. Il produit un ZIP de déploiement et sa somme SHA-256 sans moteur Docker. Pour réutiliser une interface déjà compilée, ajoute `--built-frontend`.

Crée le tag Git sur le commit testé en reprenant exactement `VERSION`. Publie le ZIP et sa somme SHA-256 sur la [page des releases du fork](https://github.com/nodeless-dev/HolyArrs/releases). GitHub fournit les sources du commit associé au tag.
