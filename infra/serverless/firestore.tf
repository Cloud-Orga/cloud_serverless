# firestore.tf

# Active l'API Firestore.
resource "google_project_service" "firestore" {
  service            = "firestore.googleapis.com"
  disable_on_destroy = false
}

# La base Firestore (mode natif, base `(default)`, région du projet) : l'état vivant du canevas. La suppression est
# autorisée pour que l'environnement puisse être détruit.
resource "google_firestore_database" "main" {
  name        = "(default)"
  location_id = var.region
  type        = "FIRESTORE_NATIVE"

  delete_protection_state = "DELETE_PROTECTION_DISABLED"
  deletion_policy         = "DELETE"

  depends_on = [google_project_service.firestore]
}

# Le front écoute seulement les chunks qu'il affiche : where chunk == "cx_cy" et updated_at > dernier snapshot.
# Firestore refuse une requête qui combine une égalité et un intervalle sans cet index composite.
resource "google_firestore_index" "pixels_chunk_updated_at" {
  database    = google_firestore_database.main.name
  collection  = "pixels"
  query_scope = "COLLECTION"

  fields {
    field_path = "chunk"
    order      = "ASCENDING"
  }

  fields {
    field_path = "updated_at"
    order      = "ASCENDING"
  }
}

# --- Lecture temps réel par le front ---------------------------------------------------------
# Le navigateur écoute seulement les chunks qu'il affiche (onSnapshot). Il LIT la collection pixels :
# toute écriture directe est refusée, elles passent toutes par la gateway puis la file (exigence du sujet).
# config/state, ratelimits/{user} et users/{user} se lisent document par document (jamais en liste) ; le reste est
# fermé. Ils ne contiennent que des compteurs et le nom et l'avatar Discord des auteurs, publics sur Discord.
resource "google_project_service" "firebaserules" {
  service            = "firebaserules.googleapis.com"
  disable_on_destroy = false
}

# Le jeu de règles de sécurité Firestore, pour les navigateurs : `pixels` lisible et jamais modifiable,
# `config/state` et `ratelimits/{user}` lisibles un document à la fois, tout le reste fermé. Les fonctions ne sont
# pas soumises aux règles.
resource "google_firebaserules_ruleset" "firestore" {
  source {
    files {
      name    = "firestore.rules"
      content = <<-EOT
        rules_version = '2';
        service cloud.firestore {
          match /databases/{database}/documents {
            match /pixels/{pixel} {
              allow read: if true;
              allow write: if false;
            }
            match /config/state {
              allow get: if true;
            }
            match /ratelimits/{user} {
              allow get: if true;
            }
            match /users/{user} {
              allow get: if true;
            }
            match /{document=**} {
              allow read, write: if false;
            }
          }
        }
      EOT
    }
  }

  depends_on = [google_firestore_database.main, google_project_service.firebaserules]
}

# Publie le jeu de règles ci-dessus sur la base : sans cette « release », les règles ne sont pas appliquées.
resource "google_firebaserules_release" "firestore" {
  name         = "cloud.firestore"
  ruleset_name = google_firebaserules_ruleset.firestore.name
}
