# Performance, montée en charge et monitoring

Mesures faites sur l'environnement `dev` (projet `servtkt-cloudnative-dev`) le 27 novembre 2026. Ce document dit ce qui a été **mesuré**, ce qui a été **corrigé** et ce qui **n'est pas prouvé**.

## 1. Le chemin d'un pixel

```
navigateur ou Discord
   -> API Gateway (clé API, ou signature Discord)
   -> proxy / discord-proxy (valide, vérifie le jeton, publie, répond 202 tout de suite)
   -> Pub/Sub : pixel-events  (file d'erreurs : pixel-events-dlq, gardée 7 jours)
   -> draw-pixel (worker : écrit dans Firestore, pixels/{x}_{y})
   -> Firestore  -> le front écoute les changements
snapshots : Cloud Scheduler (5 min) -> create-snapshot -> bucket privé (un PNG par bloc de 500 x 500)
```

Le 202 veut dire « accepté », pas « dessiné » : l'écriture est asynchrone.

## 2. Monitoring (Cloud Monitoring et Cloud Logging)

**Choix** : les services natifs de Google, configurés par Terraform (`infra/observability`). Pas d'OpenTelemetry : le code des fonctions n'est pas instrumenté, donc **il n'y a pas de traces** (Cloud Trace). La corrélation d'une requête passe par le `correlation_id` des journaux.

**Tableau de bord** « Pixel canvas : vue d'ensemble » (28 éléments) :

| Section | Ce qu'on y voit |
|---|---|
| Application serverless | requêtes par seconde, erreurs 5xx, latence p50 et p95, instances, CPU des conteneurs, par service |
| Files Pub/Sub | messages en attente, âge du plus vieux message, messages en file d'erreurs, messages publiés |
| Données et métier | requêtes Firestore par méthode et par code de réponse (`ABORTED` = contention), pixels refusés par la limite, erreurs applicatives |
| Cluster et exécuteurs | CPU et mémoire par nœud, nombre de nœuds, pods par espace de noms, pods `arc-runners` (exécuteurs GitHub), redémarrages |

**Alertes** (6, notification par e-mail) :

| Alerte | Condition |
|---|---|
| File des pixels en retard | le plus vieux message attend depuis plus de 120 s, pendant 5 min |
| Messages en file d'erreurs | au moins un message, pendant 1 min |
| Erreurs 5xx élevées | plus de 0,05 requête 5xx par seconde (environ 3 par minute) sur un service, pendant 5 min |
| Latence des proxys élevée | p95 supérieur à 1,5 s sur `proxy` ou `discord-proxy`, pendant 5 min (Discord abandonne à 3 s) |
| CPU des nœuds saturé | CPU alloué utilisé supérieur à 85 %, pendant 10 min |
| Échecs de snapshot | un échec de `create-snapshot` |

**Métriques tirées des journaux** : `pixels_rate_limited`, `application_errors` (par service), `snapshot_failures`.

**Suivre une requête de bout en bout** : dans *Logs Explorer*, `jsonPayload.correlation_id="<id>"`. Le proxy renvoie cet identifiant dans sa réponse et l'en-tête `X-Correlation-Id`.

## 3. Le test de charge

`scripts/load_test.py` (bibliothèque standard seulement) :

```
scripts/load_test.py queue --env dev --users 4000 --per-user 10      # pixels publiés comme le fait le proxy
scripts/load_test.py http  --env dev --target pixel --concurrency 40 # gateway et proxys
scripts/load_test.py cleanup --env dev                               # supprime pixels, compteurs, file d'erreurs de test
```

Le chemin web exige un vrai jeton Discord : il ne peut pas être saturé avec de faux utilisateurs. Le test publie donc directement dans Pub/Sub, ce qui éprouve la file, `draw-pixel` et Firestore (le vrai goulot). Le rapport lit Cloud Monitoring, qui publie ses points **avec 2 à 3 minutes de retard**.

## 4. Résultats mesurés

| Test | Pixels | Durée | Débit | 5xx de `draw-pixel` | File d'erreurs |
|---|---|---|---|---|---|
| 1. Avant : une requête par instance | 10 000 (2 000 utilisateurs) | 46,8 s | 214 pixels/s | jusqu'à **1 494 par minute** | 0 |
| 2. Après : 40 requêtes par instance | 10 000 (2 000 utilisateurs) | **19,0 s** | **526 pixels/s** | **0** | 0 |
| 3. Plus gros | 40 000 (4 000 utilisateurs) | 70,5 s | 568 pixels/s | 0 | 0 |
| 4. Un seul utilisateur, **avec compteur** | 20 000 | 202 s, **17 041 écrits (85 %)** | 40 pixels/s | jusqu'à **10 880 par minute** | **2 959** |
| 5. Un seul utilisateur, **sans compteur** | 20 000 | **16,8 s, 20 000 écrits** | **1 192 pixels/s** | **0** | **0** |

Détails utiles :
- Test 3 : la file amortit la rafale (7 377 messages en attente au pic, le plus vieux attend 44 s), `draw-pixel` monte à 33 instances, Firestore absorbe 336 commits par seconde avec 9,6 transactions par seconde en `ABORTED`.
- Test 4 : 93 % des transactions Firestore avortées (557 sur 599 par seconde), file de 18 436 messages, plus vieux message 198 s puis jusqu'à 393 s. Les 2 959 pixels en file d'erreurs ne sont pas perdus : ils sont gardés 7 jours et se rejouent.
- Test 5 : plus de transactions avortées, pas de message en file d'erreurs.
- `create-snapshot` a lu 26 365 pixels en 3,2 s pendant un test (un bloc touché).
- Gateway, `POST /draw` sans jeton (mesuré depuis un poste) : 46 requêtes/s à 3 connexions, 122 à 8, 316 à 32, 402 à 64.

## 5. Les corrections et leur raison

| # | Mesure | Correction |
|---|---|---|
| 1 | Cloud Run refusait des requêtes qui attendaient trop une instance libre (une requête par instance) | concurrence de **40 requêtes par instance** (1 vCPU, 512 Mo) pour `proxy`, `discord-proxy`, `draw-pixel`, `get-pixel` ; `draw-pixel` garde une instance chaude |
| 2 | le proxy rappelait Discord à chaque pixel (un trait de 25 pixels = 25 appels) | **cache de l'identité** : clé = empreinte du jeton, valide 5 min, refusé 30 s, pannes jamais gardées, un seul appel à la fois par jeton |
| 3 | des pixels tombaient en file d'erreurs | **10 tentatives** (réessais de 5 s à 2 min) au lieu de 5, et `scripts/replay_dlq.py` pour rejouer |
| 4 | chaque pixel mettait à jour **le même document** (compteur de l'utilisateur) dans sa transaction | quand la limite est « illimitée » (**20 000 par minute ou plus**), le pixel est écrit **seul** ; la limite est lue hors transaction et gardée 10 s par instance |

**Rejeu de la file d'erreurs** : `scripts/replay_dlq.py --queue pixel --dry-run` puis sans `--dry-run`. Il publie avant d'acquitter. Il refuse Discord (jeton d'interaction valable 15 minutes, commandes admin) et `prd` sans option. Un message rejoué est ordonné par son **heure d'origine** (`original_publish_time`), pour ne pas écraser un pixel redessiné entre-temps.

## 6. Limites connues et ce qui n'est pas prouvé

- **20 000 par minute n'est plus un plafond** : au-dessus, plus de comptage. La limite reste appliquée pour une valeur plus basse (champ `limit` de `ratelimits/<utilisateur>`), avec le goulot de 40 pixels par seconde par utilisateur sur ce chemin.
- **Un pixel refusé est abandonné sans prévenir le front** (le `202` est déjà parti). Le retour immédiat (réponse 429 du proxy) n'est pas fait.
- **Le plafond d'environ 570 pixels par seconde** avec beaucoup d'utilisateurs n'est pas expliqué (Pub/Sub, autoscaling ou Firestore).
- **Le chemin web complet** avec de vrais jetons Discord sous charge n'est pas testé.
- **Les alertes n'ont jamais été déclenchées** et aucun e-mail n'a été reçu ; la métrique `application_errors` n'a pas été éprouvée.
- **`create-snapshot`** : mesuré sur 26 000 pixels, au-delà c'est une extrapolation (environ 2 millions de pixels par fenêtre de 5 minutes, jamais vérifié).
- **Pas de traces** (voir la section 2).
- **Le monitoring n'est appliqué que sur `dev`.**

### Lag de navigation du front

Mesuré : le front charge un bloc en lisant ses documents Firestore, par pages de 5 000. Le bloc `9_9` contient plus de 8 000 pixels : **1,06 s par page, 3,3 Mo par page**, environ 8 200 lectures par chargement (le quota gratuit est de 50 000 par jour). Le front envoie aussi un pixel par requête, avec 8 requêtes simultanées au plus.
Solution prévue, **non réalisée** (issue #59) : servir les images des blocs (déjà dans le bucket) par des liens signés, et n'écouter Firestore que pour les pixels modifiés depuis le dernier snapshot.

## 7. Démonstration

1. Ouvrir le tableau de bord (console Google Cloud, Monitoring, Dashboards).
2. Dans un terminal : `scripts/load_test.py queue --env dev --users 4000 --per-user 10`.
3. Attendre 2 à 3 minutes (retard de publication de Monitoring) et montrer : instances de `draw-pixel`, messages en attente puis file vidée, requêtes Firestore, aucune erreur 5xx.
4. `scripts/load_test.py cleanup --env dev`.

## 8. Avant de mettre tout cela sur `prd`

- Appliquer la stack `access` sur `prd` (nouveaux droits `monitoring.editor` et `logging.configWriter` pour la CI), sinon le déploiement de la stack `observability` échouera en 403.
- Le tag de release déploie ensuite `serverless`, `frontend` et `observability` sur `prd`, après approbation de l'environnement.
