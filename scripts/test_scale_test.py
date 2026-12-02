"""Tests des verdicts de scale_test.py et de smoke_test.py, sans réseau : python3 -m unittest scripts/test_scale_test.py"""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import scale_test as st  # noqa: E402
import smoke_test as sm  # noqa: E402


class VerdictsTest(unittest.TestCase):
    def test_ecriture_complete_passe(self):
        self.assertEqual(st.verdict_write({"total": 100, "written": 100}), [])

    def test_ecriture_avec_manquants_echoue(self):
        self.assertEqual(st.verdict_write({"total": 100, "written": 97}), ["3 pixel(s) manquant(s)"])

    def test_taux_d_erreurs(self):
        self.assertEqual(st.http_error_rate({"codes": {200: 99, 503: 1}}), 0.01)
        self.assertEqual(st.http_error_rate({"codes": {}}), 1.0)  # aucune réponse = tout a échoué

    def test_lecture_saine_passe(self):
        r = {"codes": {200: 1000}, "p95": 800}
        self.assertEqual(st.verdict_read(r, 0.01, 3000), [])

    def test_lecture_trop_lente_ou_en_erreur_echoue(self):
        self.assertEqual(len(st.verdict_read({"codes": {200: 1000}, "p95": 4000}, 0.01, 3000)), 1)
        self.assertEqual(len(st.verdict_read({"codes": {200: 90, "réseau": 10}, "p95": 4000}, 0.01, 3000)), 2)

    def test_les_paliers_sont_croissants(self):
        for profile, stages in st.WRITE_STAGES.items():
            self.assertEqual(stages, sorted(stages), profile)
            self.assertLessEqual(max(stages), 250_000, "le bloc 19_19 n'a que 250 000 cases")
        for profile, stages in st.READ_STAGES.items():
            self.assertEqual(stages, sorted(stages), profile)

    def test_tableau(self):
        out = st.table([("a", "bb"), ("ccc", "d")])
        self.assertEqual(out.splitlines()[1], "---  --")


class SmokeReportTest(unittest.TestCase):
    def test_pass_fail_skip(self):
        r = sm.Report()

        def ok():
            return "ok"

        def ko():
            raise AssertionError("code 500")

        def ignore():
            raise sm.Skip("pas de clé")

        r.check("a", ok)
        r.check("b", ko)
        r.check("c", ignore)
        self.assertEqual([x[0] for x in r.rows], ["PASS", "FAIL", "SKIP"])
        self.assertTrue(r.failed())

    def test_une_exception_inattendue_est_un_echec(self):
        r = sm.Report()
        r.check("x", lambda: 1 / 0)
        self.assertEqual(r.rows[0][0], "FAIL")


if __name__ == "__main__":
    unittest.main()
