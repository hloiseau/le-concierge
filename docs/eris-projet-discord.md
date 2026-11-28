# Consultation du projet depuis Discord

Le membre peut demander à Eris si le jeu gère les manettes. Sur une mention ou une commande Eris autorisée à utiliser les outils, `read_game_project` consulte la fiche du projet publiée pour les membres du serveur. Eris cite le fichier ou la recette et distingue la démo du jeu complet. En mode discussion seule les outils restent désactivés.

L’API livre par défaut la fiche de la démo de signalétique intégrée à cette version. Depuis le harness, à la racine du dépôt le-concierge, on peut rejouer sa vérification sur la scène du workspace avec Godot 4.5.1 :

```sh
../.tools/godot/4.5.1/godot --headless --path ../remnis-signaletique --script "$PWD/tools/check_remnis_gamepad.gd"
```

Pour un autre projet, monter un document UTF-8 publié par le propriétaire dans le conteneur API à `/etc/eris/project-discord.md`, en lecture seule. Limite : 8 000 octets. Indiquer le périmètre, la révision ou l’empreinte des sources et les références des fichiers ou des vérifications. Le contenu de cette fiche est destiné à tous les membres autorisés à interroger Eris. L’API la relit à chaque consultation. Un fichier présent mais invalide rend la consultation indisponible.

L’appel ne possède aucun argument. La seule opération disponible sur le projet est la lecture de cette publication. Le développement, les installations et les délégations restent dans le harness privé, y compris pour le propriétaire du serveur.
