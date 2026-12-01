package drawpixel

// users/{user_id} : le nom et l'avatar Discord de l'auteur, lus par l'inspecteur du front seulement quand on
// clique sur un pixel. Rangés à part pour que les pixels, téléchargés par milliers, ne grossissent pas.

import (
	"context"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// maxAuthors borne la mémoire du cache ; au-delà il repart de zéro (quelques écritures en double, sans danger).
	maxAuthors = 50000
	// authorTTL : une autre instance a pu écrire un autre nom entre-temps ; on réécrit au plus une fois par période.
	authorTTL = time.Hour
)

type authorEntry struct {
	key     string
	expires time.Time
}

var (
	authorMu   sync.Mutex
	authorSeen = map[string]authorEntry{}
	authorNow  = time.Now

	// writeAuthor est une variable pour que les tests remplacent Firestore.
	writeAuthor = writeAuthorFirestore
)

// rememberAuthor écrit users/{id} seulement quand le nom ou l'avatar diffère de ce que cette instance a écrit
// récemment : pas une écriture par pixel. L'entrée est posée avant l'écriture, pour que les pixels simultanés
// du même joueur ne l'écrivent pas tous. Une panne n'empêche pas le pixel, déjà écrit.
func rememberAuthor(ctx context.Context, evt drawEvent, at time.Time) {
	name, avatar := author(evt)
	if name == "" {
		return
	}
	key := name + "\x00" + avatar
	now := authorNow()

	authorMu.Lock()
	if e, ok := authorSeen[evt.UserID]; ok && e.key == key && now.Before(e.expires) {
		authorMu.Unlock()
		return
	}
	if len(authorSeen) >= maxAuthors {
		authorSeen = map[string]authorEntry{}
	}
	authorSeen[evt.UserID] = authorEntry{key: key, expires: now.Add(authorTTL)}
	authorMu.Unlock()

	if err := writeAuthor(ctx, evt.UserID, name, avatar, at); err != nil {
		logger.WarnContext(ctx, "auteur non enregistré", "user_id", evt.UserID, "error", err.Error())
		authorMu.Lock()
		if authorSeen[evt.UserID].key == key {
			delete(authorSeen, evt.UserID) // réessayé au pixel suivant
		}
		authorMu.Unlock()
	}
}

// writeAuthorFirestore n'écrit que si le pixel qui apporte ce nom est plus récent que celui du nom enregistré :
// un vieux message réessayé ou rejoué ne remet jamais un ancien nom.
func writeAuthorFirestore(ctx context.Context, userID, name, avatar string, at time.Time) error {
	c, err := getClient()
	if err != nil {
		return err
	}
	ref := c.Collection("users").Doc(userID)
	return c.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		if err == nil {
			if last, ok := snap.Data()["updated_at"].(time.Time); ok && !last.Before(at) {
				return nil
			}
		}
		data := map[string]any{"name": name, "updated_at": at}
		if avatar != "" {
			data["avatar"] = avatar
		}
		return tx.Set(ref, data)
	})
}

func resetAuthors() {
	authorMu.Lock()
	defer authorMu.Unlock()
	authorSeen = map[string]authorEntry{}
}
