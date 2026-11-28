# Démonstration Godot de signalétique — recette du 28 novembre 2026

Périmètre : scène 2D de démonstration de la #126. Le jeu complet, les menus et les autres scènes ne sont pas couverts par cette recette.

Dans signaletique.gd, lignes 17–24, la scène sélectionne la variante 0 pour ui_left et la variante 1 pour ui_right. Lignes 12–14, les deux boutons de l’interface sélectionnent les mêmes variantes. Empreinte SHA-256 du script consulté : 92234b6cab1b9020ad9bd3a30d0d21f12a3bfd3513578decec2e0500edc39846.

Vérification sur la scène avec Godot 4.5.1 en mode headless : les événements simulés de croix directionnelle droite et gauche (boutons Godot 14 et 13) ont fait passer la variante de 0 à 1 puis de 1 à 0. Le clavier et la souris avaient été vérifiés lors de la #126. Aucun essai avec une manette physique n’est consigné.

Source complémentaire : https://github.com/hloiseau/le-concierge/issues/126
