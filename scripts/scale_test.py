#!/usr/bin/env python3
"""
scale_test.py : test de montée en charge, par paliers, avec un verdict PASS / FAIL.

Là où load_test.py fait UNE mesure, ce script enchaîne des paliers de plus en plus gros et dit à partir d'où le système
décroche. Il réutilise load_test.py (mêmes mesures, mêmes protections), puis nettoie ce qu'il a écrit.

Scénarios (--scenario, plusieurs possibles, ou « all ») :
  write   écriture : N pixels publiés d'un coup dans pixel-events (comme le proxy), à N croissant.
          Mesure le débit de bout en bout (pixels/s) et vérifie qu'AUCUN pixel ne manque.
  read    lecture : GET /pixel avec de plus en plus de connexions simultanées.
          Mesure le débit et la latence (p50 / p95 / p99), et le taux d'erreurs.
  mixed   les deux en même temps : on écrit beaucoup de pixels pendant que des lecteurs interrogent la gateway.
          Vérifie que la lecture reste rapide pendant une grosse écriture.

Profils (--profile) : quick (~5 min), standard (~12 min, par défaut), full (~25 min, va jusqu'à 150 000 pixels).

Verdict : un palier est FAIL si des pixels manquent, si le taux d'erreurs HTTP dépasse --max-error-rate, ou si la latence p95
dépasse --max-p95-ms. Le résultat global est FAIL dès qu'un palier échoue ; le code de sortie vaut alors 1.
Les mesures de Cloud Monitoring (instances, retard de la file, 5xx, file d'erreurs) sont affichées une fois, à la fin.

Exemples (depuis la racine du dépôt, après « gcloud auth login ») :
  scripts/scale_test.py --env dev                              profil standard, tous les scénarios
  scripts/scale_test.py --env dev --profile quick --scenario write
  scripts/scale_test.py --env dev --profile full --max-p95-ms 2000

SÉCURITÉ : refuse prd sans --i-know-this-is-prd (le test écrit des pixels, dans le bloc 19_19, puis les supprime).
Les pixels de test sont toujours supprimés à la fin, même en cas d'échec. Il reste tiles/19_19.png dans le bucket des
snapshots, à retirer à la main (voir load_test.py). Prévenez l'équipe avant de lancer : le test occupe dev.
Bibliothèque standard uniquement.
"""
import argparse
import datetime as dt
import os
import sys
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import load_test as lt  # noqa: E402  (même dossier)

# (nombre de pixels) par palier d'écriture, 1 000 utilisateurs fictifs
WRITE_STAGES = {
    "quick": [2_000, 10_000],
    "standard": [2_000, 10_000, 30_000, 60_000],
    "full": [2_000, 10_000, 30_000, 60_000, 100_000, 150_000],
}
# (connexions simultanées) par palier de lecture
READ_STAGES = {
    "quick": [10, 40],
    "standard": [10, 40, 100, 200],
    "full": [10, 40, 100, 200, 400],
}
# pixels écrits pendant les lectures, et connexions de lecture
MIXED = {"quick": (10_000, 20), "standard": (30_000, 40), "full": (60_000, 80)}

USERS = 1000


def ns(**kw):
    """Les arguments que load_test.py attend, avec ses valeurs par défaut."""
    base = dict(env="dev", users=USERS, per_user=1, rate=0, limit_override=None, publishers=8, timeout=900,
                target="pixel", concurrency=40, seconds=30, no_report=True)
    base.update(kw)
    return argparse.Namespace(**base)


def http_error_rate(result):
    """Part des réponses qui ne sont pas 200 (401, 5xx, erreurs réseau...)."""
    n = sum(result["codes"].values())
    ok = result["codes"].get(200, 0)
    return (n - ok) / n if n else 1.0


def verdict_write(result):
    problems = []
    if result["written"] < result["total"]:
        problems.append(f"{result['total'] - result['written']} pixel(s) manquant(s)")
    return problems


def verdict_read(result, max_error_rate, max_p95_ms):
    problems = []
    rate = http_error_rate(result)
    if rate > max_error_rate:
        problems.append(f"{rate:.1%} d'erreurs (max {max_error_rate:.1%})")
    if result["p95"] > max_p95_ms:
        problems.append(f"p95 = {result['p95']:.0f} ms (max {max_p95_ms:.0f})")
    return problems


def table(rows):
    """Tableau lisible : la première ligne est l'en-tête."""
    widths = [max(len(str(r[i])) for r in rows) for i in range(len(rows[0]))]
    out = []
    for n, r in enumerate(rows):
        out.append("  ".join(str(c).ljust(w) for c, w in zip(r, widths)).rstrip())
        if n == 0:
            out.append("  ".join("-" * w for w in widths))
    return "\n".join(out)


def run_write(args, results):
    for total in WRITE_STAGES[args.profile]:
        per_user = max(1, total // USERS)
        print(f"\n##### écriture : {per_user * USERS} pixels #####")
        r = lt.cmd_queue(ns(env=args.env, users=USERS, per_user=per_user))
        problems = verdict_write(r)
        results.append({
            "scenario": "write", "palier": f"{r['total']} pixels", "debit": f"{r['written'] / r['seconds']:.0f} px/s",
            "detail": f"{r['written']}/{r['total']} écrits en {r['seconds']:.0f} s", "problems": problems})
        # on nettoie entre deux paliers : chaque mesure part d'un état propre, et le bloc 19_19 ne déborde pas
        lt.cmd_cleanup(ns(env=args.env))
        if problems and args.stop_on_fail:
            return


def run_read(args, results):
    for conc in READ_STAGES[args.profile]:
        print(f"\n##### lecture : {conc} connexions #####")
        r = lt.cmd_http(ns(env=args.env, target="pixel", concurrency=conc, seconds=args.read_seconds))
        problems = verdict_read(r, args.max_error_rate, args.max_p95_ms)
        results.append({
            "scenario": "read", "palier": f"{conc} connexions", "debit": f"{r['rps']:.0f} req/s",
            "detail": f"p50={r['p50']:.0f} p95={r['p95']:.0f} p99={r['p99']:.0f} ms, erreurs {http_error_rate(r):.1%}",
            "problems": problems})
        if problems and args.stop_on_fail:
            return


def run_mixed(args, results):
    total, readers = MIXED[args.profile]
    seconds = max(args.read_seconds, 60)
    print(f"\n##### mixte : {total} pixels écrits pendant que {readers} connexions lisent ({seconds} s) #####")
    holder = {}

    def reader():
        holder["read"] = lt.cmd_http(ns(env=args.env, target="pixel", concurrency=readers, seconds=seconds))

    t = threading.Thread(target=reader)
    t.start()
    w = lt.cmd_queue(ns(env=args.env, users=USERS, per_user=max(1, total // USERS)))
    t.join()
    r = holder["read"]
    problems = verdict_write(w) + verdict_read(r, args.max_error_rate, args.max_p95_ms)
    results.append({
        "scenario": "mixed", "palier": f"{w['total']} px + {readers} lecteurs",
        "debit": f"{w['written'] / w['seconds']:.0f} px/s, {r['rps']:.0f} req/s",
        "detail": f"{w['written']}/{w['total']} écrits ; lecture p95={r['p95']:.0f} ms, erreurs {http_error_rate(r):.1%}",
        "problems": problems})
    lt.cmd_cleanup(ns(env=args.env))


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--env", default="dev", choices=lt.PROJECTS)
    p.add_argument("--i-know-this-is-prd", action="store_true", help="autorise la cible prd")
    p.add_argument("--profile", choices=["quick", "standard", "full"], default="standard")
    p.add_argument("--scenario", action="append", choices=["write", "read", "mixed", "all"],
                   help="à répéter pour en lancer plusieurs (défaut : all)")
    p.add_argument("--read-seconds", type=int, default=20, help="durée de chaque palier de lecture")
    p.add_argument("--max-error-rate", type=float, default=0.01, help="taux d'erreurs HTTP toléré en lecture (défaut 1 %%)")
    p.add_argument("--max-p95-ms", type=float, default=3000, help="latence p95 tolérée en lecture, en ms (défaut 3 000)")
    p.add_argument("--stop-on-fail", action="store_true", help="arrête un scénario au premier palier qui échoue")
    p.add_argument("--no-report", action="store_true", help="ne lit pas les mesures de Cloud Monitoring à la fin (gagne 3 minutes)")
    args = p.parse_args()

    if args.env == "prd" and not args.i_know_this_is_prd:
        sys.exit("refus : prd est la référence de la soutenance (ajoutez --i-know-this-is-prd si c'est voulu)")
    scenarios = args.scenario or ["all"]
    if "all" in scenarios:
        scenarios = ["write", "read", "mixed"]

    project = lt.PROJECTS[args.env]
    start = lt.now()
    results = []
    try:
        for name, run in (("write", run_write), ("read", run_read), ("mixed", run_mixed)):
            if name not in scenarios:
                continue
            try:
                run(args, results)
            except Exception as e:  # une panne réseau du poste ou de l'API ne doit pas effacer les mesures déjà faites
                print(f"\nERREUR dans le scénario {name} : {type(e).__name__}: {e}")
                results.append({"scenario": name, "palier": "interrompu", "debit": "-", "detail": f"{type(e).__name__}: {e}"[:70],
                                "problems": ["le scénario s'est interrompu"]})
    finally:
        # quoi qu'il arrive (Ctrl-C, erreur réseau...), on ne laisse pas des milliers de pixels de test
        # (le scénario « read » n'écrit rien : rien à nettoyer)
        if set(scenarios) & {"write", "mixed"}:
            print("\nnettoyage des pixels de test...")
            lt.cmd_cleanup(ns(env=args.env))

    monitoring = None
    if not args.no_report and results:
        monitoring = lt.report(project, lt.token(), start - dt.timedelta(minutes=1), lt.now())
        if monitoring and monitoring.get("dlq"):
            results.append({"scenario": "all", "palier": "file d'erreurs", "debit": "-",
                            "detail": f"{int(monitoring['dlq'])} message(s) dans la file d'erreurs",
                            "problems": ["la file d'erreurs n'est pas vide"]})

    rows = [("scénario", "palier", "débit", "résultat", "verdict")]
    failed = False
    for r in results:
        ok = not r["problems"]
        failed = failed or not ok
        rows.append((r["scenario"], r["palier"], r["debit"], r["detail"], "PASS" if ok else "FAIL : " + " ; ".join(r["problems"])))
    print("\n=== synthèse ===")
    print(table(rows))
    print("\nRÉSULTAT GLOBAL :", "FAIL" if failed else "PASS")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
