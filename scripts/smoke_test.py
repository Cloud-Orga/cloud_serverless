#!/usr/bin/env python3
"""
smoke_test.py : vérifie en une minute qu'un environnement est sain, de bout en bout, SANS rien écrire.

Ce que le script contrôle (chaque ligne dit PASS, FAIL ou SKIP) :
  infrastructure  les 8 services Cloud Run sont prêts ; les deux jobs Scheduler sont actifs, ont tourné il y a moins de
                  15 minutes et sans erreur ; un snapshot existe ; la file d'erreurs (DLQ) est vide.
  gateway         elle répond et est réveillée (GET /discord) ; la clé d'API est exigée (401 sans clé, 200 avec) ; une
                  case hors grille est refusée (400) ; un pixel vide est une réponse normale (200).
  sécurité        POST /draw sans jeton Discord : 401 ; POST /discord avec une mauvaise signature : 401 ; préflight CORS accepté
                  pour l'origine du front (204) et refusé pour une origine inconnue (403).
  front           le front répond (200).

Rien n'est écrit : que des lectures et des requêtes refusées d'avance. Le script est donc sans danger sur prd. Il ne publie
aucun pixel : pour tester l'écriture et la montée en charge, voir scale_test.py.

Usage (depuis la racine du dépôt, après « gcloud auth login ») :
  scripts/smoke_test.py --env dev
  scripts/smoke_test.py --env prd

La clé d'API n'est jamais affichée. Elle est lue dans le projet de l'environnement (gcloud services api-keys), ou dans la
variable PIXEL_API_KEY si elle est définie ; si aucune des deux n'est accessible, les tests avec clé sont ignorés (SKIP).
Code de sortie : 0 si aucun test n'échoue, 1 sinon. Bibliothèque standard uniquement.
"""
import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request

PROJECTS = {"dev": "servtkt-cloudnative-dev", "prd": "servtkt-cloudnative-prd"}
REGION = "europe-west1"
SERVICES = {"admin-cmd", "create-snapshot", "discord-proxy", "draw-pixel", "front", "get-pixel", "proxy", "render-grid"}
JOBS = {"snapshot-every-5-minutes", "gateway-warmer"}
MAX_JOB_AGE = dt.timedelta(minutes=15)  # les deux jobs tournent toutes les 5 minutes
WARM_MS = 1500  # au-delà, la gateway dormait (réveil ~3 s) : le warmer ne tourne pas


def sh(*cmd, check=True):
    p = subprocess.run(cmd, capture_output=True, text=True)
    if check and p.returncode != 0:
        raise RuntimeError((p.stderr or p.stdout).strip().splitlines()[-1] if (p.stderr or p.stdout).strip() else "échec de " + cmd[0])
    return p.stdout.strip()


def http(url, method="GET", headers=None, body=None, timeout=20):
    """(code, en-têtes en minuscules, corps, durée en ms). Un code d'erreur HTTP n'est pas une exception."""
    req = urllib.request.Request(url, data=body, method=method, headers=headers or {})
    t = time.time()
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            code, hdr, data = r.status, r.headers, r.read()
    except urllib.error.HTTPError as e:
        code, hdr, data = e.code, e.headers, e.read()
    ms = (time.time() - t) * 1000
    return code, {k.lower(): v for k, v in hdr.items()}, data.decode("utf-8", "replace"), ms


class Report:
    def __init__(self):
        self.rows = []

    def check(self, name, fn):
        """Lance fn() : elle renvoie un détail (PASS), lève AssertionError (FAIL) ou Skip."""
        try:
            detail = fn()
            self.rows.append(("PASS", name, detail or ""))
        except Skip as e:
            self.rows.append(("SKIP", name, str(e)))
        except AssertionError as e:
            self.rows.append(("FAIL", name, str(e)))
        except Exception as e:  # une commande qui échoue ou un réseau coupé : c'est un échec du test, pas du script
            self.rows.append(("FAIL", name, f"{type(e).__name__}: {e}"))
        s, n, d = self.rows[-1]
        print(f"{s:4}  {n}" + (f"  ({d})" if d else ""))

    def failed(self):
        return any(s == "FAIL" for s, _, _ in self.rows)


class Skip(Exception):
    pass


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--env", default="dev", choices=PROJECTS)
    a = p.parse_args()
    project = PROJECTS[a.env]
    r = Report()
    ctx = {}

    print(f"=== smoke test de {a.env} ({project}) ===\n")

    # ---- découverte : adresses de l'environnement (toujours via gcloud, donc toujours le bon environnement) ----
    def find_gateway():
        host = sh("gcloud", "api-gateway", "gateways", "describe", "pixel-gw", "--location", REGION, "--project", project,
                  "--format=value(defaultHostname)")
        assert host, "gateway pixel-gw introuvable"
        ctx["gw"] = "https://" + host
        return host

    def find_front():
        url = sh("gcloud", "run", "services", "describe", "front", "--region", REGION, "--project", project, "--format=value(status.url)")
        assert url, "service front introuvable"
        ctx["front"] = url
        return url

    r.check("adresse de la gateway", find_gateway)
    r.check("adresse du front", find_front)

    # la clé d'API est lue dans le projet de l'environnement demandé (jamais affichée) ; PIXEL_API_KEY la remplace
    key = os.environ.get("PIXEL_API_KEY")
    if not key:
        key = sh("gcloud", "services", "api-keys", "get-key-string", "pixel-api-key", "--project", project,
                 "--format=value(keyString)", check=False) or None
    ctx["key"] = key

    # ---- infrastructure ----
    def services_ready():
        data = json.loads(sh("gcloud", "run", "services", "list", "--region", REGION, "--project", project, "--format=json"))
        ready = {d["metadata"]["name"] for d in data
                 if any(c.get("type") == "Ready" and c.get("status") == "True" for c in d.get("status", {}).get("conditions", []))}
        missing = SERVICES - ready
        assert not missing, "pas prêt ou absent : " + ", ".join(sorted(missing))
        return f"{len(ready)} services prêts"

    def jobs_enabled():
        data = json.loads(sh("gcloud", "scheduler", "jobs", "list", "--location", REGION, "--project", project, "--format=json"))
        jobs = {d["name"].split("/")[-1]: d for d in data}
        problems = []
        for name in sorted(JOBS):
            job = jobs.get(name)
            if not job or job.get("state") != "ENABLED":
                problems.append(f"{name} : absent ou inactif")
                continue
            last = job.get("lastAttemptTime")
            if not last:
                problems.append(f"{name} : n'a jamais tourné")
                continue
            age = dt.datetime.now(dt.timezone.utc) - dt.datetime.fromisoformat(last.replace("Z", "+00:00"))
            if age > MAX_JOB_AGE:
                problems.append(f"{name} : dernier passage il y a {int(age.total_seconds() // 60)} min")
            elif job.get("status", {}).get("code"):  # un statut présent = la dernière exécution a échoué
                problems.append(f"{name} : dernière exécution en erreur ({job['status'].get('message', 'code ' + str(job['status']['code']))})")
        assert not problems, " ; ".join(problems)
        return ", ".join(sorted(JOBS))

    def snapshot_exists():
        # generated_at n'avance que lorsqu'un pixel a changé (le worker n'écrit pas de version inutile) : sur un
        # environnement au repos, un vieux snapshot est normal. Le signe de santé est le job Scheduler ci-dessus.
        meta = json.loads(sh("gcloud", "storage", "cat", f"gs://{project}-snapshots/meta/last_snapshot.json"))
        when = dt.datetime.fromisoformat(meta["generated_at"].replace("Z", "+00:00"))
        age = dt.datetime.now(dt.timezone.utc) - when
        return f"dernier changement il y a {int(age.total_seconds() // 60)} min"

    def dlq_empty():
        out = sh("gcloud", "pubsub", "subscriptions", "pull", "pixel-events-dlq-hold", "--project", project, "--limit", "1", "--format=json")
        assert json.loads(out or "[]") == [], "la file d'erreurs contient des messages (voir docs/operations.md)"
        return "vide"

    r.check("services Cloud Run prêts", services_ready)
    r.check("jobs Scheduler actifs et récents, sans erreur", jobs_enabled)
    r.check("un snapshot existe", snapshot_exists)
    r.check("file d'erreurs vide", dlq_empty)

    # ---- gateway ----
    gw = ctx.get("gw")

    def need_gw():
        if not gw:
            raise Skip("adresse de la gateway inconnue")

    def need_key():
        need_gw()
        if not ctx["key"]:
            raise Skip("clé d'API inconnue (droit « api-keys » manquant, ou PIXEL_API_KEY non définie)")

    def awake():
        need_gw()
        code, _, body, ms = http(gw + "/discord")
        assert code == 200 and '"ok"' in body, f"code {code}, corps {body[:80]!r}"
        assert ms < WARM_MS, f"{ms:.0f} ms : la gateway dormait (voir le job gateway-warmer)"
        return f"{ms:.0f} ms"

    def key_required():
        need_gw()
        code, _, _, _ = http(gw + "/pixel?x=1&y=1")
        assert code == 401, f"code {code}, attendu 401"

    def read_with_key():
        need_key()
        code, _, body, ms = http(gw + "/pixel?x=1&y=1", headers={"x-api-key": ctx["key"]})
        assert code == 200, f"code {code}"
        assert "empty" in json.loads(body), "réponse inattendue"
        return f"{ms:.0f} ms"

    def out_of_grid():
        need_key()
        code, _, _, _ = http(gw + "/pixel?x=10000&y=0", headers={"x-api-key": ctx["key"]})
        assert code == 400, f"code {code}, attendu 400"

    r.check("gateway réveillée (GET /discord)", awake)
    r.check("clé d'API exigée (401 sans clé)", key_required)
    r.check("lecture d'un pixel avec la clé (200)", read_with_key)
    r.check("case hors grille refusée (400)", out_of_grid)

    # ---- sécurité ----
    def draw_without_token():
        need_key()
        code, _, _, _ = http(gw + "/draw", "POST", {"Content-Type": "application/json", "x-api-key": ctx["key"]},
                             b'{"x":1,"y":1,"color":1}')
        assert code == 401, f"code {code}, attendu 401"

    def bad_signature():
        need_gw()
        code, _, _, _ = http(gw + "/discord", "POST", {"Content-Type": "application/json", "X-Signature-Ed25519": "00" * 64,
                                                       "X-Signature-Timestamp": str(int(time.time()))}, b'{"type":1}')
        assert code == 401, f"code {code}, attendu 401"

    def allowed_origin():
        """Une origine déclarée dans cors_allowed_origins (le tfvars fait foi : l'adresse « courte » du front n'y est pas)."""
        try:
            text = open(f"infra/serverless/{a.env}.tfvars", encoding="utf-8").read()
        except OSError:
            return None
        m = re.search(r"cors_allowed_origins\s*=\s*\[(.*?)\]", text, re.S)
        urls = re.findall(r'"(https://[^"]+)"', m.group(1)) if m else []
        return urls[0] if urls else None

    def cors_allowed():
        need_gw()
        origin = allowed_origin()
        if not origin:
            raise Skip("aucune origine https dans cors_allowed_origins (lancez le script depuis la racine du dépôt)")
        code, hdr, _, _ = http(gw + "/draw", "OPTIONS", {"Origin": origin, "Access-Control-Request-Method": "POST"})
        assert code == 204, f"code {code}, attendu 204"
        assert hdr.get("access-control-allow-origin") == origin, "en-tête Access-Control-Allow-Origin absent"
        return origin

    def cors_refused():
        need_gw()
        code, hdr, _, _ = http(gw + "/draw", "OPTIONS", {"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"})
        assert code == 403, f"code {code}, attendu 403"
        assert "access-control-allow-origin" not in hdr, "une origine inconnue reçoit un en-tête d'autorisation"

    r.check("/draw sans jeton Discord refusé (401)", draw_without_token)
    r.check("mauvaise signature Discord refusée (401)", bad_signature)
    r.check("CORS accepté pour l'origine du front (204)", cors_allowed)
    r.check("CORS refusé pour une origine inconnue (403)", cors_refused)

    # ---- front ----
    def front_up():
        if not ctx.get("front"):
            raise Skip("adresse du front inconnue")
        code, _, _, ms = http(ctx["front"] + "/")
        assert code == 200, f"code {code}"
        return f"{ms:.0f} ms"

    r.check("le front répond (200)", front_up)

    n = len(r.rows)
    counts = {s: sum(1 for x in r.rows if x[0] == s) for s in ("PASS", "FAIL", "SKIP")}
    print(f"\n{n} contrôles : {counts['PASS']} PASS, {counts['FAIL']} FAIL, {counts['SKIP']} SKIP")
    print("RÉSULTAT :", "FAIL" if r.failed() else "PASS")
    sys.exit(1 if r.failed() else 0)


if __name__ == "__main__":
    main()
