"""python3 -I -m unittest discover -s scripts/dangcongsan -p 'test_*.py'"""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import dcs_build as b  # noqa: E402
import dcs_classify as c  # noqa: E402
import dcs_fetch as f  # noqa: E402
import dcs_ocr as o  # noqa: E402
import dcs_text as t  # noqa: E402


class Encodings(unittest.TestCase):
    def test_tcvn3(self):
        self.assertEqual(t.tcvn3_to_unicode("Ban chÊp hµnh Trung \xad¬ng"), "Ban chấp hành Trung ương")
        self.assertEqual(t.convert_run("§¶ng céng s¶n", ".VnTime"), "Đảng cộng sản")
        self.assertEqual(t.convert_run("nghÞ quyÕt", ".VnTimeH"), "NGHỊ QUYẾT")

    def test_vni(self):
        self.assertEqual(t.vni_to_unicode("Ban chaáp haønh Trung öông Ñaûng"), "Ban chấp hành Trung ương Đảng")
        self.assertEqual(t.vni_to_unicode("Nghò quyeát"), "Nghị quyết")

    def test_detect(self):
        self.assertEqual(c.encoding_of("Ban Chấp hành Trung ương Đảng Cộng sản Việt Nam " * 3), "unicode")
        self.assertEqual(c.encoding_of("Ban chÊp hµnh Trung \xad¬ng §¶ng céng s¶n ViÖt Nam " * 3), "tcvn3")


class Identity(unittest.TestCase):
    def test_numbers(self):
        self.assertEqual(b.canonical_number("76/KL/TW"), "76-KL/TW")
        self.assertEqual(b.canonical_number("36/NQ-TW"), "36-NQ/TW")
        self.assertEqual(b.canonical_number(" 40 - HD/BTCTW"), "40-HD/BTCTW")
        self.assertEqual(b.canonical_number("342-QÐ/BTCTW"), "342-QĐ/BTCTW")
        self.assertEqual(b.canonical_number("1225/QĐ-TTg"), "1225/QĐ-TTg")  # State: left as is
        self.assertTrue(b.PARTY_NUMBER_RE.match("529-CV/VPTW/nb"))

    def test_slug(self):
        self.assertEqual(b.from_slug("https://x/van-ban-cua-dang/quyet-dinh-so-245-qd-tw-ngay-24-01-2025-cua-bo-chinh-tri.html"),
                         ("245-QĐ/TW", "2025-01-24"))
        self.assertEqual(b.from_slug("https://x/huong-dan-19-hd-vptw-ngay-10-8-2026-cua-van-phong.html"), ("", "2026-08-10"))

    def test_type(self):
        self.assertEqual(b.doc_type_of("114-KL/TW", "kết luận", "")[0], "Kết luận")
        self.assertEqual(b.doc_type_of("228-QĐ/TW", "Quy định", "")[0], "Quy định")
        self.assertEqual(b.doc_type_of("71-KH/BTCTW", "Văn bản khác", "")[0], "Kế hoạch")
        self.assertEqual(b.doc_type_of("1232-CV/BTCTW", "Hướng dẫn", "")[0], "Công văn")

    def test_title(self):
        self.assertEqual(b.full_title("Kết luận", "114-KL/TW", "Bộ Chính trị", "Về tiếp tục hoàn thiện bộ máy"),
                         "Kết luận số 114-KL/TW của Bộ Chính trị về tiếp tục hoàn thiện bộ máy")
        self.assertEqual(b.full_title("Quy định", "228-QĐ/TW", "Ban Bí thư", "Quy định của Ban Bí thư về sinh hoạt đảng trực tuyến"),
                         "Quy định số 228-QĐ/TW của Ban Bí thư về sinh hoạt đảng trực tuyến")

    def test_identity_from_text(self):
        own = b.identity_from_text("BAN CHẤP HÀNH TRUNG ƯƠNG BAN TỔ CHỨC * Số 40 - HD/BTCTW ĐẢNG CỘNG SẢN VIỆT NAM "
                                   "Hà Nội, ngày 3 tháng 10 năm 2025 HƯỚNG DẪN … Căn cứ Kết luận số 210-KL/TW, ngày 12 tháng 11 năm 2025")
        self.assertEqual(own, {"number": "40-HD/BTCTW", "type": "Hướng dẫn", "issued": "2025-10-03"})


class Html(unittest.TestCase):
    def test_structure(self):
        blocks = [("p", "QUY ĐỊNH"), ("p", "Chương I"), ("p", "Điều 1. Phạm vi"), ("p", "1. Quy định này …"),
                  ("p", "a) điểm"), ("p", "Điều 2. Đối tượng"), ("table", [["A", "B"]])]
        html, rep = b.build_html("T", "dangcongsan-tulieu-1", blocks, [("pl.docx", [("p", "PHỤ LỤC")])])
        self.assertTrue(rep["structured"])
        self.assertIn('class="prov-article" id="dangcongsan-tulieu-1-dieu:1"', html)
        self.assertIn('id="dangcongsan-tulieu-1-dieu:1/khoan:1/diem:a"', html)
        self.assertIn('<div class="doc-region-appendix">', html)
        plain, rep = b.build_html("T", "p", [("p", "1. Thống nhất …"), ("p", "Điều 3. trích")], [])
        self.assertFalse(rep["structured"])
        self.assertNotIn("prov-", plain)


class Listing(unittest.TestCase):
    ROW = ('<tr>{stt}<td>128-KL/TW</td><td><a href="/van-ban/kl-128.html"><p>Về Vân Phong</p></a></td>'
           '<td>20/11/2026</td><td>20/11/2026</td><td></td></tr>')
    HEAD = '<th>Số hiệu</th><th>Trích yếu</th><th>Ngày ban hành</th><th>Ngày hiệu lực</th><th>Tập tin</th>'

    def page(self, head, row):
        return ('<div class="list-legal-document-table"><table><thead><tr>' + head + '</tr></thead><tbody>'
                + row + '</tbody></table></div>')

    def test_columns_by_header(self):
        want = [{"number": "128-KL/TW", "href": "/van-ban/kl-128.html", "title": "Về Vân Phong", "issued": "20/11/2026"}]
        self.assertEqual(f.parse_listing(self.page(self.HEAD, self.ROW.format(stt=""))), want)
        # tulieu added a leading STT column on 2026-11-25
        stt = self.page("<th>STT</th>" + self.HEAD, self.ROW.format(stt="<td>1</td>"))
        self.assertEqual(f.parse_listing(stt), want)

    def test_unknown_layout_gives_no_rows(self):
        head = self.HEAD.replace("Số hiệu", "Ký hiệu")
        self.assertEqual(f.parse_listing(self.page(head, self.ROW.format(stt=""))), [])


class Fetch(unittest.TestCase):
    def test_quote(self):
        self.assertEqual(f.quote_url("https://h/upload/QĐ 1.pdf"), "https://h/upload/Q%C4%90%201.pdf")
        self.assertEqual(f.quote_url("https://h/a%20b.pdf"), "https://h/a%20b.pdf")

    def test_source_doc_id(self):
        self.assertEqual(f.source_doc_id("tulieu", "/he-thong-van-ban/van-ban-cua-dang/nghi-quyet-so-37-nqtw-192"), "tulieu-192")
        a = f.source_doc_id("tulieu", "/he-thong-van-ban/van-ban-cua-dang/chi-thi-ve-viec-to-chuc-tet-binh-ngo-nam-2026.html")
        b = f.source_doc_id("tulieu", "/he-thong-van-ban/van-ban-cua-dang/ket-luan-phuong-huong-quy-ii-2026.html")
        self.assertTrue(a.startswith("tulieu-") and len(a) > 20 and a != b)

    def test_sniff(self):
        self.assertEqual(c.sniff(b"%PDF-1.4"), "pdf")
        self.assertEqual(c.sniff(b"<!DOCTYPE html><html>"), "html")
        self.assertEqual(c.sniff(b""), "empty")


class Sync(unittest.TestCase):
    def test_partial_crawl_updates_previous_records(self):
        import json as _json
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            prev = [{"url": "u-old", "site": "org"}, {"url": "u-2", "site": "org", "attachments": []}]
            with open(os.path.join(d, "records.jsonl"), "w") as fh:
                fh.write("".join(_json.dumps(r) + "\n" for r in prev))
            fresh = [f.Record(site="org", url="u-new", source_doc_id="n"), f.Record(site="org", url="u-2", source_doc_id="2")]
            orig = f.crawl
            f.crawl = lambda site, fx, files, pages, log: fresh if pages == 2 else (_ for _ in ()).throw(AssertionError(pages))
            try:
                self.assertEqual(f.main(["--site", "org", "--cache-dir", d, "--out-dir", d, "--refresh-pages", "2"]), 0)
            finally:
                f.crawl = orig
            urls = [_json.loads(x)["url"] for x in open(os.path.join(d, "records.jsonl"))]
            self.assertEqual(urls, ["u-new", "u-2", "u-old"])

    def test_blocked_portal_leaves_records(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "records.jsonl"), "w") as fh:
                fh.write('{"url": "u-old"}\n')
            orig = f.crawl

            def blocked(*_a):
                raise RuntimeError("org: page 1 has no document table")
            f.crawl = blocked
            try:
                self.assertEqual(f.main(["--site", "org", "--cache-dir", d, "--out-dir", d, "--refresh-pages", "3"]), 2)
            finally:
                f.crawl = orig
            self.assertEqual(open(os.path.join(d, "records.jsonl")).read(), '{"url": "u-old"}\n')

    def test_push_settles_refusals_until_metadata_changes(self):
        import dcs_push as p
        import json as _json
        import tempfile
        with tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False) as fh:
            fh.write(_json.dumps({"source_doc_id": "a", "action": "full", "ok": True}) + "\n")
            fh.write(_json.dumps({"source_doc_id": "b", "action": "queue", "ok": False, "status": 422, "meta_hash": "h1"}) + "\n")
            fh.write(_json.dumps({"source_doc_id": "c", "action": "queue", "ok": False, "status": 502, "meta_hash": "h1"}) + "\n")
        done = p.load_done(fh.name)
        os.unlink(fh.name)
        self.assertTrue(p.is_done(done, "a", "full", "x"))
        self.assertTrue(p.is_done(done, "b", "queue", "h1"))
        self.assertFalse(p.is_done(done, "b", "queue", "h2"), "metadata changed: tried again")
        self.assertFalse(p.is_done(done, "c", "queue", "h1"), "server error: tried again")


class PushGiveUp(unittest.TestCase):
    def _results(self, rows):
        import json as _json
        import tempfile
        fh = tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False)
        fh.write("".join(_json.dumps(r) + "\n" for r in rows))
        fh.close()
        self.addCleanup(os.unlink, fh.name)
        return fh.name

    def test_413_is_final(self):
        import dcs_push as p
        done = p.load_done(self._results([{"source_doc_id": "a", "action": "full", "ok": False, "status": 413, "meta_hash": "h"}]))
        self.assertTrue(p.is_done(done, "a", "full", "h"))

    def test_streaks(self):
        import dcs_push as p
        rows = []
        for i in range(5):  # five runs, the server fails on "bad" every time
            rows.append({"source_doc_id": "bad", "action": "full", "ok": False, "status": 500, "run": f"r{i}"})
            rows.append({"source_doc_id": f"ok{i}", "action": "queue", "ok": True, "status": 200, "run": f"r{i}"})
        # DNS: transport errors say nothing about the document
        rows += [{"source_doc_id": "dns", "action": "full", "ok": False, "status": 0, "run": f"d{i}",
                  "answer": {"error": {"message": "transport: Temporary failure in name resolution"}}} for i in range(6)]
        # an outage run: three or more pushes, all failed with 500
        rows += [{"source_doc_id": s, "action": "full", "ok": False, "status": 500, "run": "out"} for s in ("x", "y", "back")]
        # a success ends a streak
        rows += [{"source_doc_id": "back", "action": "full", "ok": False, "status": 500, "run": f"b{i}"} for i in range(4)]
        rows.append({"source_doc_id": "back", "action": "full", "ok": True, "status": 200, "run": "b9"})
        # a request the server hung on counts
        rows += [{"source_doc_id": "slow", "action": "scan", "ok": False, "status": 0, "run": f"s{i}",
                  "answer": {"error": {"message": "transport: timed out"}}} for i in range(2)]
        st = p.failure_streaks(self._results(rows))
        self.assertEqual(st[("bad", "full")], (5, "HTTP 500"))
        self.assertNotIn(("dns", "full"), st)
        self.assertNotIn(("x", "full"), st)
        self.assertNotIn(("back", "full"), st)
        self.assertEqual(st[("slow", "scan")][0], 2)

    def test_poison_document_given_up(self):
        import dcs_push as p
        import json as _json
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            md = {"source_doc_id": "bad", "doc_number": "01-QĐ/TW", "issue_date": "2026-01-05", "title": "t"}
            with open(os.path.join(d, "plan.jsonl"), "w", encoding="utf-8") as fh:
                fh.write(_json.dumps({"case": "catalogue", "metadata": md, "why": "no file"}) + "\n")
            mh = p.meta_hash(md)
            with open(os.path.join(d, "push-results.jsonl"), "w", encoding="utf-8") as fh:
                for i in range(5):
                    fh.write(_json.dumps({"source_doc_id": "bad", "action": "queue", "ok": False, "status": 500,
                                          "meta_hash": mh, "run": f"r{i}"}) + "\n")
            calls = []
            orig, env = p.post, os.environ.get("WERAG_API_KEY")
            p.post = lambda *a, **k: calls.append(a) or (500, {})
            os.environ["WERAG_API_KEY"] = "k"
            try:
                self.assertEqual(p.main([d]), 0, "a given-up document is no server error")
                self.assertEqual(calls, [])
                last = _json.loads(open(os.path.join(d, "push-results.jsonl"), encoding="utf-8").read().splitlines()[-1])
                self.assertTrue(last["gave_up"])
                self.assertIn("5 lần chạy", last["reason"])
                self.assertTrue(p.is_done(p.load_done(os.path.join(d, "push-results.jsonl")), "bad", "queue", mh))
                # a fourth failure only: tried, and still exit 4
                with open(os.path.join(d, "push-results.jsonl"), "w", encoding="utf-8") as fh:
                    fh.write(_json.dumps({"source_doc_id": "bad", "action": "queue", "ok": False, "status": 500,
                                          "meta_hash": mh, "run": "r0"}) + "\n")
                self.assertEqual(p.main([d]), 4)
                self.assertEqual(len(calls), 1)
            finally:
                p.post = orig
                if env is None:
                    os.environ.pop("WERAG_API_KEY", None)
                else:
                    os.environ["WERAG_API_KEY"] = env


class Ocr(unittest.TestCase):
    PAGE1 = ("BAN CHẤP HÀNH TRUNG ƯƠNG\n*\nSố 231-QĐ/TW\nBỘ CHÍNH TRỊ\nBỎ CHÍNH TRỈ\n27-11-2026 15:07:24 +07:00\n"
             "ĐẢNG CỘNG SẢN VIỆT NAM\nHà Nội, ngày 25 tháng 11 năm 2026\nQUY ĐỊNH\nvề trách nhiệm\n"
             "Điều 1. Phạm vi\n1. Quy định này quy định về nguyên tắc, nội dung,\nhình thức và trách nhiệm.\n15.QUDTW231.DOC")

    def test_clean_page_drops_stamp_and_footer(self):
        lines = o.clean_page(self.PAGE1)
        for gone in ("27-11-2026 15:07:24 +07:00", "BỘ CHÍNH TRỊ", "BỎ CHÍNH TRỈ", "15.QUDTW231.DOC"):
            self.assertNotIn(gone, lines)
        for keep in ("BAN CHẤP HÀNH TRUNG ƯƠNG", "Số 231-QĐ/TW", "ĐẢNG CỘNG SẢN VIỆT NAM", "QUY ĐỊNH"):
            self.assertIn(keep, lines)
        self.assertEqual(o.clean_page("13\n2. Kết luận các phiên họp.\n- 14 -"), ["2. Kết luận các phiên họp."])
        # one page number per edge: figures of a table at the bottom stay
        self.assertEqual(o.clean_page("Tổng cộng\n12\n7\n3"), ["Tổng cộng", "12", "7"])

    def test_join_lines(self):
        pars = o.join_lines(o.clean_page(self.PAGE1))
        self.assertIn("1. Quy định này quy định về nguyên tắc, nội dung, hình thức và trách nhiệm.", pars)
        self.assertIn("Điều 1. Phạm vi", pars)
        self.assertIn("QUY ĐỊNH", pars)  # a heading in capitals is not glued to the next line
        # a wrapped citation "Điều 5 Quy định này" is not an article heading
        self.assertEqual(o.join_lines(["3. Thực hiện theo quy định tại", "Điều 5 Quy định này."]),
                         ["3. Thực hiện theo quy định tại Điều 5 Quy định này."])

    def test_articles_in_order(self):
        self.assertTrue(o.articles_in_order(["Điều 1. A", "1. x", "Điều 2. B", "ĐIỀU 3. C"]))
        self.assertTrue(o.articles_in_order(["không có điều nào"]))
        self.assertFalse(o.articles_in_order(["Điều 1. A", "Điều 3. C"]))  # "Điều 2" misread
        self.assertFalse(o.articles_in_order(["Điều 1. A", "Điều 5 Quy định này", "Điều 2. B"]))
        # a Quyết định (Điều 1-2) then the Quy chế it issues, from Điều 1 again
        self.assertTrue(o.articles_in_order(["Điều 1. A", "Điều 2. B", "QUY CHẾ", "Điều 1. X", "Điều 2. Y"]))

    def test_seal_noise(self):
        tail = ["Điều 9. Hiệu lực", "a) Mục 7", "Nơi nhận:", "- Lưu Văn phòng Trung ương Đảng.", "CÔNG",
                "BAN CHẤP HÀNH TRUNG ƯƠNG", "DAN", "AM", "Trần Cẩm Tú"]
        self.assertEqual(o.drop_seal_noise(tail),
                         ["Điều 9. Hiệu lực", "a) Mục 7", "Nơi nhận:", "- Lưu Văn phòng Trung ương Đảng.",
                          "BAN CHẤP HÀNH TRUNG ƯƠNG", "Trần Cẩm Tú"])
        misread = ["xử lý.", "TAM BỘ CHÍNH TRỊ", "SAN", "Nơi nhân:", "- Lưu VP.", "CÔNG", "AM", "Trần Cẩm Tú"]
        self.assertEqual(o.drop_seal_noise(misread), ["xử lý.", "TAM BỘ CHÍNH TRỊ", "Nơi nhân:", "- Lưu VP.", "Trần Cẩm Tú"])
        # "Tạm thời" is not "TAM" (T/M): nothing dropped after it
        temp = ["Điều 3. X", "Tạm thời áp dụng", "12", "a)"]
        self.assertEqual(o.drop_seal_noise(temp), temp)
        table = ["Biểu 1", "STT", "1", "2", "Hà Nội"]
        self.assertEqual(o.drop_seal_noise(table), table)  # no signature block: nothing dropped

    def test_split_glued_articles(self):
        pars = ["Điều 1. Phạm vi", "2. Áp dụng đối với các tổ chức đảng. Điều 2. Mục đích, yêu cầu", "1. Mục đích",
                "Thực hiện theo quy định. Điều 5. của Quy định khác"]
        out = o.split_glued_articles(pars)
        self.assertEqual(out[:4], ["Điều 1. Phạm vi", "2. Áp dụng đối với các tổ chức đảng.", "Điều 2. Mục đích, yêu cầu",
                                   "1. Mục đích"])
        self.assertEqual(out[4], "Thực hiện theo quy định. Điều 5. của Quy định khác")  # not the next number: kept
        self.assertTrue(o.articles_in_order(out))

    def test_degenerate(self):
        self.assertTrue(o.degenerate("\n".join(["*"] * 40)))
        self.assertFalse(o.degenerate("\n".join(f"dòng {i}" for i in range(40))))

    def test_safe_fix_keeps_letters(self):
        self.assertTrue(o.safe_fix("đăng", "đảng"))
        self.assertTrue(o.safe_fix("tham những", "tham nhũng"))
        self.assertTrue(o.safe_fix("dịnh", "định"))  # đ/d is a diacritic
        self.assertTrue(o.safe_fix("sau :", "sau:"))
        self.assertTrue(o.safe_fix("các các", "các"))
        self.assertFalse(o.safe_fix("rình", "trình"))  # a letter added: not an OCR diacritic slip
        self.assertFalse(o.safe_fix("Bộ Chính trị", "Ban Bí thư"))
        self.assertFalse(o.safe_fix("231-QĐ/TW", "231-QĐ/TƯ"))
        self.assertFalse(o.safe_fix("QĐ", "QD"))  # capitals: an abbreviation
        self.assertFalse(o.safe_fix("x", "x"))

    def test_fix_positions(self):
        self.assertEqual(o.fix_positions("đăng ký", "đăn"), [])
        self.assertEqual(o.fix_positions("tổ chức đăng viên", "đăng"), [8])
        # twice in the paragraph, reported once: which one is not known
        self.assertEqual(o.fix_positions("tố cáo của tổ chức, tố chức", "tố"), [])
        self.assertEqual(o.fix_positions("cấp uý, cán bộ uý", "uý", 2), [4, 15])  # reported as often as found
        self.assertEqual(o.fix_positions("Quyết định 231-QĐ/TW", "QĐ"), [])  # inside a code
        self.assertEqual(o.fix_positions("đồng chí Trần Cấm Tú", "Trần Cấm Tú"), [])  # a name
        self.assertEqual(o.fix_positions("Chi bộ họp", "Chi"), [0])  # capital at the start is fine

    def test_proofread_applies_one_spot(self):
        orig = o.spell_batch
        o.spell_batch = lambda batch: [{"paragraph": batch[0][0], "wrong": "tố", "correct": "tổ"},
                                       {"paragraph": batch[0][0], "wrong": "đăng", "correct": "đảng"}]
        try:
            out, fixes, unspelled = o.proofread(["các tố chức, cấp uỷ đăng phải làm", "BAN CHẤP HÀNH"], 1)
        finally:
            o.spell_batch = orig
        self.assertEqual(out[0], "các tổ chức, cấp uỷ đảng phải làm")
        self.assertEqual(unspelled, 0)
        self.assertEqual(len(fixes), 2)

    def test_same_text(self):
        a = " ".join(f"từ{i}" for i in range(200))
        self.assertTrue(o.same_text(a, a.replace("từ5 ", "tu5 ")))
        self.assertFalse(o.same_text(a, " ".join(f"khác{i}" for i in range(200))))
        self.assertFalse(o.same_text(a, a + " " + " ".join(f"phụ lục{i}" for i in range(200))))  # main + appendix

    def test_names_number(self):
        self.assertEqual(o.names_number([["p", "SỐ 231-QĐ/TW"]], "231-QĐ/TW"), 2)
        self.assertEqual(o.names_number([["p", "Sô 231 - QĐ/TW"]], "231-QĐ/TW"), 2)
        self.assertEqual(o.names_number([["p", "Số 131-KL/TW"]], "31-KL/TW"), 0)
        self.assertEqual(o.names_number([["p", "PHỤ LỤC (Kèm theo Quy định số 231-QĐ/TW)"]], "231-QĐ/TW"), 0)
        # another document that only cites the number
        self.assertEqual(o.names_number([["p", "Số 45-KH/BTCTW"], ["p", "KẾ HOẠCH thực hiện Quy định số 231-QĐ/TW"]],
                                        "231-QĐ/TW"), 0)
        # the header pattern missed it ("/" read as "I"), "Số" + the number is there
        self.assertEqual(o.names_number([["p", "Số: 231 -QĐ/TW"]], "231-QĐ/TW"), 2)

    def rec(self, head="SỐ 231-QĐ/TW", **kw):
        good = " ".join(["Ban Chấp hành Trung ương quy định về trách nhiệm"] * 40)
        blocks = [["p", head], ["p", "Hà Nội, ngày 25 tháng 11 năm 2026"], ["p", good]]
        r = {"parts": [{"name": "a.pdf", "source": "ocr", "blocks": blocks}], "pages": 1, "chars": len(good),
             "bad_pages": [], "fixes": [], "dict_rate": 0.99, "vi_quality": 0.98}
        r.update(kw)
        return r

    def test_gate(self):
        entry = {"metadata": {"doc_number": "231-QĐ/TW", "issue_date": "2026-11-25"}}
        self.assertTrue(o.gate(entry, self.rec())[0])
        ok, info = o.gate(entry, self.rec(head="SỐ 232-QĐ/TW"))
        self.assertFalse(ok)
        self.assertIn("232-QĐ/TW", info["held"][0])
        ok, info = o.gate(entry, self.rec(head="PHỤ LỤC"))  # no number in the header: held
        self.assertFalse(ok)
        self.assertIn("không thấy số hiệu", info["held"][0])
        self.assertFalse(o.gate(entry, self.rec(dict_rate=0.8))[0])
        self.assertFalse(o.gate(entry, self.rec(bad_pages=["a.pdf#2"]))[0])
        gap = self.rec()
        gap["parts"][0]["blocks"] += [["p", "Điều 1. A"], ["p", "Điều 3. C"]]
        ok, info = o.gate(entry, gap)
        self.assertFalse(ok)
        self.assertIn("số Điều không liền nhau", info["held"][0])
        other_day = {"metadata": {"doc_number": "231-QĐ/TW", "issue_date": "2025-01-17"}}
        self.assertFalse(o.gate(other_day, self.rec())[0])  # same number, another term

    def test_spell_prompt_matches_template(self):
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "config", "prompt_templates",
                            "spellcheck_review.yaml")
        if not os.path.exists(path):
            self.skipTest("config not in this tree (image)")
        with open(path, encoding="utf-8") as fh:
            body = fh.read().split("content: |", 1)[1]
        text = "\n".join(ln[6:] if ln.startswith("      ") else ln.strip() for ln in body.split("\n")).strip()
        self.assertEqual(text, o.SPELL_PROMPT)


class OcrBlankPages(unittest.TestCase):
    def test_blank_page_is_not_misread(self):
        import tempfile
        import pymupdf
        doc = pymupdf.open()
        doc.new_page()  # blank
        pg = doc.new_page()
        pg.draw_rect(pymupdf.Rect(50, 50, 550, 750), color=(0, 0, 0), fill=(0, 0, 0))  # ink
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "a.pdf")
            doc.save(path)
            entry = {"parts": [{"name": "a.pdf", "path": path}]}
            pages = os.path.join(d, "pages")
            rec = {"parts": [], "bad_pages": ["a.pdf#1", "a.pdf#2"]}
            self.assertEqual(o.finalize(entry, rec, pages)["bad_pages"], ["a.pdf#2"])
            # a blank page whose OCR answered with text (looped): still bad
            with open(path, "rb") as fh:
                sha = o.hashlib.sha256(fh.read()).hexdigest()
            os.makedirs(os.path.join(pages, sha[:2]))
            with open(os.path.join(pages, sha[:2], f"{sha}_1_{o.page_tag()}.txt"), "w") as fh:
                fh.write("* * * *")
            self.assertEqual(o.finalize(entry, rec, pages)["bad_pages"], ["a.pdf#1", "a.pdf#2"])


class OcrFailures(unittest.TestCase):
    def test_one_bad_page_is_the_documents_failure(self):
        import urllib.error
        from unittest import mock
        o.OCR_BREAKER.ok()
        err = urllib.error.HTTPError("u", 500, "boom", {}, None)
        with mock.patch.object(o, "post_json", side_effect=err), mock.patch.object(o.time, "sleep"):
            with self.assertRaises(RuntimeError) as cm:
                o.ocr_page(b"png")
        self.assertNotIsInstance(cm.exception, o.Down)
        o.OCR_BREAKER.ok()
        refused = urllib.error.HTTPError("u", 413, "too big", {}, None)
        with mock.patch.object(o, "post_json", side_effect=refused):
            with self.assertRaises(RuntimeError):
                o.ocr_page(b"png")
        self.assertEqual(o.OCR_BREAKER.fails, 0)  # a refusal says nothing about the server

    def test_breaker_opens_after_consecutive_failures(self):
        b = o.Breaker("x", limit=3)
        b.failed("e")
        b.failed("e")
        with self.assertRaises(o.Down):
            b.failed("e")
        b.ok()
        b.check()

    def test_spell_non_json_is_no_findings(self):
        from unittest import mock
        o.SPELL_BREAKER.ok()
        with mock.patch.object(o, "post_json", side_effect=ValueError("not json")):
            self.assertIsNone(o.spell_batch([(0, "một đoạn văn bản")]))


class PushRequestCutoff(unittest.TestCase):
    def run_push(self, entry: dict, ledger: list) -> list:
        import json as _json
        import tempfile
        from unittest import mock
        import dcs_push as push
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "plan.jsonl"), "w", encoding="utf-8") as fh:
                fh.write(_json.dumps(entry, ensure_ascii=False) + "\n")
            with open(os.path.join(d, "push-results.jsonl"), "w", encoding="utf-8") as fh:
                for r in ledger:
                    fh.write(_json.dumps(r) + "\n")
            calls = []
            with mock.patch.object(push, "post", lambda api, path, h, fields, *x, **k: calls.append(fields)
                                   or (200, {"data": {}})), \
                    mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
                self.assertEqual(push.main([d]), 0)
            return calls

    def test_old_document_gets_a_catalogue_row_only(self):
        md = {"source_doc_id": "tulieu-9", "doc_number": "41-NQ/TW", "issue_date": "2004-11-15", "title": "t"}
        calls = self.run_push({"case": "catalogue", "why": "không có tệp", "metadata": md}, [])
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["mode"], "catalogue")
        self.assertNotIn("request_full_text", calls[0]["metadata"])

    def test_old_document_queued_before_is_left_alone(self):
        md = {"source_doc_id": "tulieu-9", "doc_number": "41-NQ/TW", "issue_date": "2004-11-15", "title": "t"}
        calls = self.run_push({"case": "catalogue", "why": "x", "metadata": md},
                              [{"source_doc_id": "tulieu-9", "action": "queue", "ok": True}])
        self.assertEqual(calls, [])

    def test_recent_document_is_queued(self):
        md = {"source_doc_id": "tulieu-8", "doc_number": "32-NQ/TW", "issue_date": "2026-11-06", "title": "t"}
        calls = self.run_push({"case": "ocr", "why": "scan", "metadata": md}, [])
        self.assertIn('"request_full_text": "true"', calls[0]["metadata"])


class PushHeldDraft(unittest.TestCase):
    def setUp(self):
        import tempfile
        import pymupdf
        self.tmp = tempfile.TemporaryDirectory()
        d = self.tmp.name
        doc = pymupdf.open()
        doc.new_page()
        self.pdf = os.path.join(d, "scan.pdf")
        doc.save(self.pdf)
        os.makedirs(os.path.join(d, "drafts"))
        with open(os.path.join(d, "drafts", "tulieu-7.md"), "w", encoding="utf-8") as fh:
            fh.write("SỐ 207-QĐ/TW\n\nĐiều 1. Phạm vi\n")

    def tearDown(self):
        self.tmp.cleanup()

    def push(self, issue_date: str) -> list:
        import json as _json
        from unittest import mock
        import dcs_push as push
        d = self.tmp.name
        md = {"source_doc_id": "tulieu-7", "doc_number": "207-NQ/TW", "issue_date": issue_date, "title": "t"}
        entry = {"case": "ocr", "why": "scan", "metadata": md,
                 "parts": [{"name": "scan.pdf", "path": self.pdf}, {"name": "copy.pdf", "path": self.pdf}],
                 "ocr": {"held": ["số hiệu trên trang 207-NQ/TW, trong bản OCR 207-QĐ/TW"], "draft": "drafts/tulieu-7.md",
                         "draft_parts": ["scan.pdf"], "engine_label": "screenai-ocr + spell"}}
        with open(os.path.join(d, "plan.jsonl"), "w", encoding="utf-8") as fh:
            fh.write(_json.dumps(entry, ensure_ascii=False) + "\n")
        open(os.path.join(d, "push-results.jsonl"), "w").close()
        calls = []
        with mock.patch.object(push, "post", lambda api, path, h, fields, *x, **k: calls.append((path, fields, x))
                               or (200, {"data": {"draft": {"status": "ready"}}})), \
                mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
            self.assertEqual(push.main([d]), 0)
        return calls

    def test_held_scan_becomes_a_draft_with_its_text(self):
        import pymupdf
        calls = self.push("2026-07-26")
        self.assertEqual(len(calls), 1)
        path, fields, rest = calls[0]
        self.assertEqual(path, "/system/legal-documents/push-scan")
        self.assertIn("Điều 1. Phạm vi", fields["ocr_markdown"])
        self.assertEqual(fields["ocr_engine"], "screenai-ocr + spell")
        self.assertIn("trong bản OCR 207-QĐ/TW", fields["review_note"])
        self.assertEqual(pymupdf.open(stream=rest[1], filetype="pdf").page_count, 1)  # the duplicate copy left out

    def test_failed_draft_is_pushed_again_and_refused_one_goes_to_queue(self):
        import json as _json
        from unittest import mock
        import dcs_push as push
        self.push("2026-07-26")
        d = self.tmp.name
        led = os.path.join(d, "push-results.jsonl")
        md = _json.loads(open(os.path.join(d, "plan.jsonl"), encoding="utf-8").read())["metadata"]
        # the server made a failed draft: not done
        with open(led, "w", encoding="utf-8") as fh:
            fh.write(_json.dumps({"source_doc_id": "tulieu-7", "action": "draft", "status": 200, "ok": False,
                                  "meta_hash": push.meta_hash(md)}) + "\n")
        calls = []
        with mock.patch.object(push, "post", lambda api, path, h, fields, *x, **k: calls.append(path)
                               or (200, {"data": {"draft": {"status": "failed"}}})), \
                mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
            push.main([d])
        self.assertEqual(calls, ["/system/legal-documents/push-scan"])
        last = _json.loads(open(led, encoding="utf-8").read().splitlines()[-1])
        self.assertFalse(last["ok"])
        # refused (422): the TVPL queue
        with open(led, "w", encoding="utf-8") as fh:
            fh.write(_json.dumps({"source_doc_id": "tulieu-7", "action": "draft", "status": 422, "ok": False,
                                  "meta_hash": push.meta_hash(md)}) + "\n")
        calls = []
        with mock.patch.object(push, "post", lambda api, path, h, fields, *x, **k: calls.append(fields)
                               or (200, {"data": {}})), \
                mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
            push.main([d])
        self.assertIn('"request_full_text": "true"', calls[0]["metadata"])

    def test_in_review_document_is_not_pushed_full(self):
        import json as _json
        from unittest import mock
        import dcs_push as push
        d = self.tmp.name
        md = {"source_doc_id": "tulieu-7", "doc_number": "207-NQ/TW", "issue_date": "2026-07-26", "title": "t"}
        with open(os.path.join(d, "plan.jsonl"), "w", encoding="utf-8") as fh:
            fh.write(_json.dumps({"case": "text", "text_source": "ocr", "why": "ocr", "html": "h.html", "metadata": md},
                                 ensure_ascii=False) + "\n")
        with open(os.path.join(d, "push-results.jsonl"), "w", encoding="utf-8") as fh:
            fh.write(_json.dumps({"source_doc_id": "tulieu-7", "action": "draft", "ok": True}) + "\n")
        calls = []
        with mock.patch.object(push, "post", lambda *x, **k: calls.append(x) or (200, {})), \
                mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
            self.assertEqual(push.main([d]), 0)
        self.assertEqual(calls, [])

    def test_old_held_scan_stays_catalogue_only(self):
        calls = self.push("2016-03-01")
        self.assertEqual(calls[0][0], "/system/legal-documents/push")
        self.assertEqual(calls[0][1]["mode"], "catalogue")

    def test_draft_markdown(self):
        rec = {"parts": [{"name": "a", "blocks": [["p", "Điều 1. A"], ["table", [["STT", "Nội dung"], ["1", "x"]]]]},
                         {"name": "pl", "blocks": [["p", "PHỤ LỤC"]]}]}
        self.assertEqual(o.draft_markdown(rec), "Điều 1. A\n\nSTT | Nội dung\n1 | x\n\nPHỤ LỤC\n")
        self.assertEqual(o.draft_markdown(rec, {(0, 0): 1, (1, 0): 3}),
                         "<!-- page 1 -->\n\nĐiều 1. A\n\nSTT | Nội dung\n1 | x\n\n<!-- page 3 -->\n\nPHỤ LỤC\n")

    def test_page_starts_from_cached_page_texts(self):
        import pymupdf
        d = self.tmp.name
        doc = pymupdf.open()
        doc.new_page()
        doc.new_page()
        path = os.path.join(d, "two.pdf")
        doc.save(path)
        sha = o.hashlib.sha256(open(path, "rb").read()).hexdigest()
        pages = os.path.join(d, "pages")
        os.makedirs(os.path.join(pages, sha[:2]))
        for n, t in ((1, "Điều 1. Phạm vi điều chỉnh của quy định"), (2, "2. Đối tượng áp dụng là các cấp uỷ")):
            with open(os.path.join(pages, sha[:2], f"{sha}_{n}_{o.page_tag()}.txt"), "w", encoding="utf-8") as fh:
                fh.write(t)
        entry = {"parts": [{"name": "two.pdf", "path": path}]}
        rec = {"parts": [{"name": "two.pdf", "source": "ocr", "blocks": [
            ["p", "Điều 1. Phạm vi điều chỉnh của quy định"], ["p", "2. Đối tượng áp dụng là các cấp ủy"]]}]}
        self.assertEqual(o.page_starts(entry, rec, pages), {(0, 0): 1, (0, 1): 2})


class PushOcrFallback(unittest.TestCase):
    def test_refused_ocr_text_goes_back_to_queue(self):
        import json as _json
        import tempfile
        from unittest import mock
        import dcs_push as push
        with tempfile.TemporaryDirectory() as d:
            md = {"source_doc_id": "tulieu-1", "doc_number": "231-QĐ/TW", "issue_date": "2026-11-25", "title": "t"}
            with open(os.path.join(d, "plan.jsonl"), "w", encoding="utf-8") as fh:
                fh.write(_json.dumps({"case": "text", "text_source": "ocr", "why": "ocr", "html": "h.html",
                                      "metadata": md}, ensure_ascii=False) + "\n")
            with open(os.path.join(d, "h.html"), "w") as fh:
                fh.write("<p>x</p>")
            with open(os.path.join(d, "push-results.jsonl"), "w", encoding="utf-8") as fh:
                fh.write(_json.dumps({"source_doc_id": "tulieu-1", "action": "full", "status": 422, "ok": False,
                                      "meta_hash": push.meta_hash(md)}) + "\n")
            calls = []
            with mock.patch.object(push, "post", lambda api, path, h, fields, *x, **k: calls.append((path, fields))
                                   or (200, {"data": {"full_text_requested": True}})), \
                    mock.patch.dict(os.environ, {"WERAG_API_KEY": "k"}):
                self.assertEqual(push.main([d]), 0)
            self.assertEqual(len(calls), 1)
            self.assertEqual(calls[0][1]["mode"], "catalogue")
            self.assertIn('"request_full_text": "true"', calls[0][1]["metadata"])


if __name__ == "__main__":
    unittest.main()
