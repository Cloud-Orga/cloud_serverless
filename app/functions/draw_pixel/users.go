package drawpixel

// users/{user_id} : le nom et l'avatar Discord de l'auteur, lus par l'inspecteur du front seulement quand on
// clique sur un pixel. Rangés à part pour que les pixels, téléchargés par milliers, ne grossissent pas.

import (
	"context"
	"sync"

	"cloud.google.com/go/firestore"
)

// maxAuthors borne la mémoire du cache ; au-delà il repart de zéro (quelques écritures en double, sans danger).
const maxAuthors = 50000

var (
	authorMu   sync.Mutex
	authorSeen = map[string]string{}

	// writeAuthor est une variable pour que les tests remplacent Firestore.
	writeAuthor = writeAuthorFirestore
)

// rememberAuthor écrit users/{id} seulement si le nom ou l'avatar diffère de ce que cette instance a déjà
// écrit : pas une écriture par pixel. Une panne n'empêche pas le pixel, déjà écrit.
func rememberAuthor(ctx context.Context, evt drawEvent) {
	name, avatar := author(evt)
	if name == "" {
		return
	}
	key := name + "\x00" + avatar
	authorMu.Lock()
	known := authorSeen[evt.UserID] == key
	authorMu.Unlock()
	if known {
		return
	}
	if err := writeAuthor(ctx, evt.UserID, name, avatar); err != nil {
		logger.WarnContext(ctx, "auteur non enregistré", "user_id", evt.UserID, "error", err.Error())
		return
	}
	authorMu.Lock()
	if len(authorSeen) >= maxAuthors {
		authorSeen = map[string]string{}
	}
	authorSeen[evt.UserID] = key
	authorMu.Unlock()
}

func writeAuthorFirestore(ctx context.Context, userID, name, avatar string) error {
	c, err := getClient()
	if err != nil {
		return err
	}
	data := map[string]any{"name": name, "updated_at": firestore.ServerTimestamp}
	if avatar != "" {
		data["avatar"] = avatar
	}
	_, err = c.Collection("users").Doc(userID).Set(ctx, data)
	return err
}

func resetAuthors() {
	authorMu.Lock()
	defer authorMu.Unlock()
	authorSeen = map[string]string{}
}
