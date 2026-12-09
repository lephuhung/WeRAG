#!/usr/bin/env python3
"""Crawl vbpl.vn (central documents) into the WeRAG legal catalogue format.

Keeps the catalogue fresh without waiting for a new Hugging Face snapshot of
th1nhng0/vietnamese-legal-documents. Sources, all public (checked 2026-10-12):

  list       POST <gateway>/qtdc/public/doc/all ({total, items[]}, at most
             100 items per page; total is capped at 10000, so paging runs
             until a short page)
  recent     GET <gateway>/qtdc/public/doc/latest: the documents of the last
             ~6 months with the effFrom/updatedDate the list rows lack
  detail     GET <gateway>/qtdc/public/doc/{id} (metadata + full text HTML)
  relations  GET <gateway>/qtdc/public/doc/{id}/diagram: documentNamesByType =
             this document acts on others, documentNamesBySource = others act
             on it. The detail's "references" field the HF crawler read is
             now null.

  <gateway> = https://vbpl-bientap-gateway.moj.gov.vn/api. Until 2026-12-06
  the list and relations came from Next.js server actions on vbpl.vn; since
  2026-12-07 vbpl.vn answers every scripted request with a WAF browser
  challenge, while the gateway serves the same data as JSON.

Document ids are the ones of the HF dataset and of legal_documents, so the
output imports over the existing catalogue.

Every run lists the whole central catalogue, then fetches detail, full text
and relations only for documents that are new or whose list row changed
(status, dates, updatedDate). The gateway list rows carry no effFrom,
effTo or updatedDate: a row keeps the stored values of the fields it lacks,
and /latest refreshes effFrom/updatedDate of the recent documents, so the
change signature stays comparable with the rows stored before. State lives in <out-dir>/state.sqlite and is
committed per document, so an interrupted run resumes where it stopped.
After crawling, the full set is exported:

  documents.jsonl  one row per kept document, HF metadata field names
                   (read by cmd/legal-catalog-import), then every other
                   central document with its list metadata only
                   ("metadata_only": true; translations left out); a
                   kept document whose detail never came and failed
                   FETCH_FAILED_RUNS runs in a row also has
                   "fetch_failed": true (queued for another source)
  relations.jsonl  raw portal relations {doc_id, other_doc_id, relationship},
                   doc_id acting on other_doc_id with the portal label
  html/<id>.html   full text as published on vbpl.vn, except for documents
                   "Hết hiệu lực toàn bộ" (metadata only)

Kept documents follow scripts/legal_catalog/prepare_vbpl.py: central
issuers, the NĐ30 registry types, issued on or after --min-year.

--province <vbpl unit id> (repeatable) crawls local documents of those
provinces instead (types and year filtered the same way). The local list is
sorted newest first, so listing stops at the first page older than
--min-year; the portal search cannot filter by province itself.

A stored full text is removed only when its document turns fully expired;
an empty text for another document keeps the stored one. More expiry
removals in one run than --max-expired-removals (default max(200, 2 % of
the documents holding HTML)) and none is applied: the export is written as
usual and the crawl exits 3 (EXIT_HELD) so the sync imports, pushes and then
records the run as failed; --allow-mass-expiry lets them through once.

Usage:
  python3 -I scripts/legal_catalog/crawl_vbpl.py <out-dir> [--limit N]
  go run ./cmd/legal-catalog-import -documents <out-dir>/documents.jsonl \\
      -relations <out-dir>/relations.jsonl -snapshot YYYY-MM-DD
"""

import argparse
import datetime as dt
import hashlib
import json
import os
import re
import sqlite3
import sys
import time
import urllib.error
import urllib.request

SITE = "https://vbpl.vn"
GATEWAY = "https://vbpl-bientap-gateway.moj.gov.vn/api/qtdc/public/doc"
LIST_URL = GATEWAY + "/all"
RECENT_URL = GATEWAY + "/latest?pageNumber={}&pageSize={}"
DETAIL_URL = GATEWAY + "/{}"
DIAGRAM_URL = GATEWAY + "/{}/diagram"
# The gateway answers at most this many rows per page, whatever is asked.
GATEWAY_PAGE_MAX = 100
# List-row fields /latest knows and the gateway list rows lack.
RECENT_FIELDS = ("effFrom", "effTo", "updatedDate")
# The portal's WAF answers 403 to non-browser user agents and, since
# 2026-12-04, to a request without Accept-Language (every page, at once: the
# whole night failed on the list page).
USER_AGENT = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
ACCEPT_LANGUAGE = "vi-VN,vi;q=0.9,en;q=0.8"
# 403/429 mean "too fast": back off for long. Some documents answer 500 every
# time, so server errors get only a few short retries before being skipped —
# except on the catalogue list, where a 5xx is the portal's nightly outage
# (02:30 VN, seen 2026-10-15..17): there they get the long back-off too,
# because nothing can be crawled without the list.
THROTTLE_STATUS = {403, 429}
SERVER_ERROR_STATUS = {500, 502, 503, 504}
SERVER_ERROR_RETRIES = 2

# Fully expired documents keep metadata only (decided 2026-10-12): the
# catalogue must still answer "this document is no longer in force", but its
# text must not be served as current law. Partial expiry, suspension and
# "Không còn phù hợp" keep the full text.
EXPIRED_STATUS = "Hết hiệu lực toàn bộ"

# A run whose documents would turn fully expired (HTML removed) in larger
# numbers than max(200, 2 % of the documents holding HTML) is a portal
# glitch until a person says otherwise (--allow-mass-expiry): none is
# removed, the export stays consistent and the crawl exits EXIT_HELD.
MASS_EXPIRY_MIN = 200
MASS_EXPIRY_SHARE = 0.02
# Exit code of a crawl that held something back (mass expiry): the export
# files are complete and consistent, the import may run, but the run must
# end as failed so a person looks (deploy/vbpl-sync/sync.sh).
EXIT_HELD = 3

# Smaller pages are the portal's empty HTML shells (83 bytes), not a full
# text: same threshold as MinHTMLBytes in internal/vbpl.
MIN_HTML_BYTES = 200

# Relation codes of the portal front-end (enum in its JS bundle).
RELATION_LABELS = {
    1: "Bãi bỏ", 2: "Bản dịch", 3: "Căn cứ", 4: "Dẫn chiếu",
    5: "Đình chỉ thi hành", 6: "Đính chính", 7: "Hợp nhất",
    8: "Hướng dẫn áp dụng", 9: "Quy định chi tiết, hướng dẫn thi hành",
    10: "Sửa đổi, bổ sung", 11: "Tạm ngưng hiệu lực", 12: "Thay thế",
    13: "Bổ sung", 14: "Giải thích", 15: "Công bố", 16: "Sửa đổi",
    17: "Gia hạn hiệu lực", 18: "Tiếp tục còn hiệu lực",
}

# Same selection as prepare_vbpl.py (decided 2026-10-09).
ND30_TYPES = {
    "Nghị quyết", "Quyết định", "Chỉ thị", "Quy chế", "Quy định", "Thông cáo",
    "Thông báo", "Hướng dẫn", "Chương trình", "Kế hoạch", "Phương án", "Đề án",
    "Dự án", "Báo cáo", "Biên bản", "Tờ trình", "Hợp đồng", "Công văn",
    "Công điện", "Bản ghi nhớ", "Bản thỏa thuận", "Giấy ủy quyền", "Giấy mời",
    "Giấy giới thiệu", "Giấy nghỉ phép", "Phiếu gửi", "Phiếu chuyển", "Phiếu báo",
    "Thư công",
}
QPPL_TYPES = {
    "Hiến pháp", "Bộ luật", "Luật", "Pháp lệnh", "Nghị định", "Thông tư",
    "Thông tư liên tịch",
}
# English translations duplicate documents the list already holds.
STUB_SKIP_TYPES = {"Bản dịch văn bản"}
LOCAL_ISSUER = re.compile(
    r"UBND|HĐND|Ủy ban nhân dân|Uỷ ban nhân dân|Hội đồng nhân dân|tỉnh|Tỉnh|thành phố|Thành phố|TP\.")

SCHEMA = """
CREATE TABLE IF NOT EXISTS docs (
    id         TEXT PRIMARY KEY,
    list_sig   TEXT NOT NULL,
    list_item  TEXT NOT NULL,
    kept       INTEGER NOT NULL,
    fetched_sig TEXT,
    detail     TEXT,
    diagram    TEXT,
    fetched_at TEXT,
    error      TEXT,
    fail_runs  INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT);
"""
# Columns added after the first crawls: the state file comes back from MinIO
# every night, so an older one gains them in place (open_state).
UPGRADES = (
    ("fail_runs", "ALTER TABLE docs ADD COLUMN fail_runs INTEGER NOT NULL DEFAULT 0"),
)
# Consecutive failed fetch runs after which a never-fetched kept document is
# exported with "fetch_failed": true, so the importer queues it for another
# source (the operators' / TVPL extension queue). One bad night queues nothing.
FETCH_FAILED_RUNS = 2


class Client:
    """Sequential HTTP client with a fixed pause and back-off on throttling."""

    def __init__(self, delay, retries):
        self.delay = delay
        self.retries = retries
        self.last = 0.0
        self.requests = 0

    def fetch(self, url, data=None, headers=None, patient=False):
        """patient=True retries server errors as long as throttling (the
        request is essential, e.g. the list), else only a few times."""
        hdrs = {"User-Agent": USER_AGENT, "Accept-Language": ACCEPT_LANGUAGE, "Referer": SITE + "/"}
        hdrs.update(headers or {})
        for attempt in range(self.retries + 1):
            wait = self.last + self.delay - time.monotonic()
            if wait > 0:
                time.sleep(wait)
            self.last = time.monotonic()
            self.requests += 1
            req = urllib.request.Request(url, data=data, headers=hdrs, method="POST" if data else "GET")
            try:
                with urllib.request.urlopen(req, timeout=120) as resp:
                    return resp.read().decode("utf-8", errors="replace")
            except urllib.error.HTTPError as e:
                if e.code in SERVER_ERROR_STATUS and not patient and attempt < SERVER_ERROR_RETRIES:
                    reason, pause = f"HTTP {e.code}", 5 * (attempt + 1)
                elif e.code in THROTTLE_STATUS | (SERVER_ERROR_STATUS if patient else set()) \
                        and attempt < self.retries:
                    reason, pause = f"HTTP {e.code}", min(30 * 2 ** attempt, 600)
                else:
                    raise
            except (urllib.error.URLError, TimeoutError, ConnectionError) as e:
                if attempt == self.retries:
                    raise
                reason, pause = str(e), min(30 * 2 ** attempt, 600)
            log(f"  {reason} on {url[:90]}, retry in {pause}s")
            time.sleep(pause)
        raise RuntimeError("unreachable")

    def gateway(self, url, body=None, patient=False):
        """The "data" of a gateway JSON answer (GET, or POST of body);
        ValueError when the gateway reports a failure."""
        data = None if body is None else json.dumps(body, ensure_ascii=False).encode("utf-8")
        headers = {"Accept": "application/json", "Origin": SITE}
        if data is not None:
            headers["Content-Type"] = "application/json"
        payload = json.loads(self.fetch(url, data=data, headers=headers, patient=patient))
        if not isinstance(payload, dict) or payload.get("success") is not True:
            msg = payload.get("message") or payload.get("messageCode") if isinstance(payload, dict) else payload
            raise ValueError(str(msg)[:200])
        return payload.get("data")


def open_state(db):
    """Create the state schema, or bring an older state file up to date."""
    db.executescript(SCHEMA)
    have = {row[1] for row in db.execute("PRAGMA table_info(docs)")}
    with db:
        for column, stmt in UPGRADES:
            if column not in have:
                db.execute(stmt)
    return db


def log(msg):
    print(f"{dt.datetime.now():%H:%M:%S} {msg}", flush=True)


def vn_date(value):
    if not value:
        return ""
    try:
        return dt.datetime.fromisoformat(value.replace("Z", "+00:00")).strftime("%d/%m/%Y")
    except ValueError:
        return value


def join_unique(values):
    return ", ".join(dict.fromkeys(v.strip() for v in values if v and v.strip()))


def list_signature(item):
    """The list-row fields whose change means the document must be refetched."""
    return json.dumps([
        item.get("docNum"), item.get("title"), (item.get("effStatus") or {}).get("name"),
        item.get("issueDate"), item.get("effFrom"), item.get("effTo"), item.get("updatedDate"),
    ], ensure_ascii=False)


def in_provinces(item, provinces):
    return bool(set(item.get("administrativeUnitIds") or []) & set(provinces))


def is_kept(item, min_year, all_central, provinces=None):
    if provinces:
        return in_provinces(item, provinces) and \
            (item.get("docType") or {}).get("name") in ND30_TYPES | QPPL_TYPES and \
            issued_since(item, min_year, unknown=True)
    if all_central:
        return True
    if (item.get("docType") or {}).get("name") not in ND30_TYPES | QPPL_TYPES:
        return False
    if LOCAL_ISSUER.search(item.get("agencyName") or "") or item.get("administrativeUnitIds"):
        return False
    return issued_since(item, min_year, unknown=True)


def issued_since(doc, min_year, unknown):
    """A few list rows carry no issueDate while the detail has it, so the list
    keeps them (unknown=True) and the export decides on the detail."""
    try:
        return int((doc.get("issueDate") or "")[:4]) >= min_year
    except ValueError:
        return unknown


def recent_fields(client):
    """{id: {effFrom, effTo, updatedDate}} of the documents /latest lists
    (about the last 6 months, newest first). Optional: on a failure the rows
    keep their stored values."""
    out, page = {}, 1
    try:
        while True:
            res = client.gateway(RECENT_URL.format(page, GATEWAY_PAGE_MAX)) or {}
            items = res.get("items") or []
            for item in items:
                if item.get("id"):
                    out[str(item["id"])] = {k: item[k] for k in RECENT_FIELDS if k in item}
            if len(items) < GATEWAY_PAGE_MAX:
                break
            page += 1
    except (urllib.error.URLError, ValueError, TimeoutError, ConnectionError) as e:
        log(f"recent documents page {page}: {e} (the stored effFrom/updatedDate stay)")
    log(f"{len(out)} recent documents with their update date")
    return out


def merge_list_item(stored, item, recent):
    """The gateway row over the stored one: fields the row lacks (effFrom,
    effTo, updatedDate, docAbs…) keep their stored value, /latest's values
    win for the recent documents."""
    merged = dict(stored or {})
    merged.update(item)
    merged.update(recent or {})
    return merged


def crawl_list(client, db, args):
    page, seen = 1, 0
    size = max(1, min(args.page_size, GATEWAY_PAGE_MAX))
    level = "DIA_PHUONG" if args.province else "TRUNG_UONG"
    recent = recent_fields(client)
    listed = set()
    while True:
        res = client.gateway(LIST_URL, {
            "pageNumber": page, "pageSize": size, "sortBy": "issueDate",
            "sortDirection": "desc", "agencyLevel": level,
        }, patient=True)
        if not isinstance(res, dict) or not isinstance(res.get("items", []), list):
            raise SystemExit(f"list page {page}: unexpected response: {str(res)[:200]!r}")
        items = [i for i in res.get("items") or [] if i.get("id")]
        ids = [str(i["id"]) for i in items]
        if items and listed.issuperset(ids):
            raise SystemExit(f"list page {page}: only rows already listed (paging ignored?)")
        listed.update(ids)
        stored = {}
        for i in range(0, len(ids), 500):
            chunk = ids[i:i + 500]
            stored.update((r[0], json.loads(r[1])) for r in db.execute(
                "SELECT id, list_item FROM docs WHERE id IN (%s)" % ",".join("?" * len(chunk)), chunk))
        with db:
            for item in items:
                if args.province and not in_provinces(item, args.province):
                    continue
                item = merge_list_item(stored.get(str(item["id"])), item, recent.get(str(item["id"])))
                db.execute(
                    "INSERT INTO docs (id, list_sig, list_item, kept) VALUES (?,?,?,?) "
                    "ON CONFLICT(id) DO UPDATE SET list_sig=excluded.list_sig, "
                    "list_item=excluded.list_item, kept=excluded.kept",
                    (str(item["id"]), list_signature(item), json.dumps(item, ensure_ascii=False),
                     int(is_kept(item, args.min_year, args.all_central, args.province))))
        seen += len(items)
        if page == 1 or page % 50 == 0:
            log(f"list page {page}: {seen}")
        # total is capped at 10000: the list ends with a short page
        if len(items) < size:
            log(f"listed {seen} {level} documents")
            return
        if args.province and not any(issued_since(i, args.min_year, unknown=False) for i in items):
            log(f"listed {seen} {level} documents, the rest issued before {args.min_year}")
            return
        page += 1


def mass_expiry_limit(args, html_dir):
    """How many stored full texts one run may remove for turning fully
    expired: --max-expired-removals, else max(200, 2 % of the documents
    holding HTML)."""
    if getattr(args, "max_expired_removals", None) is not None:
        return args.max_expired_removals
    try:
        held = sum(1 for n in os.listdir(html_dir) if n.endswith(".html"))
    except OSError:
        held = 0
    return max(MASS_EXPIRY_MIN, int(held * MASS_EXPIRY_SHARE))


def save_fetched(db, doc_id, detail, diagram, sig):
    with db:
        db.execute(
            "UPDATE docs SET detail=?, diagram=?, fetched_sig=?, fetched_at=?, error=NULL, fail_runs=0 WHERE id=?",
            (json.dumps(detail, ensure_ascii=False), json.dumps(diagram, ensure_ascii=False),
             sig, dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds"), doc_id))


def crawl_documents(client, db, args):
    """Fetch the new or changed documents. The stored full text is removed
    only when a document turns fully expired; an empty text for any other
    document keeps the previous one (fetched again next run). The expiry
    removals wait until the end of the run: more than mass_expiry_limit of
    them and none is applied (the documents keep their old row and text and
    are fetched again next run), summary "mass_expiry_held"."""
    where = "kept=1" if args.refetch_all else \
        "kept=1 AND (fetched_sig IS NULL OR fetched_sig <> list_sig)"
    todo = [r[0] for r in db.execute(f"SELECT id FROM docs WHERE {where} ORDER BY id")]
    if args.limit:
        todo = todo[:args.limit]
    log(f"{len(todo)} documents to fetch")
    html_dir = os.path.join(args.out_dir, "html")
    os.makedirs(html_dir, exist_ok=True)
    limit = mass_expiry_limit(args, html_dir)
    started = time.monotonic()
    fetched = failed = empty_kept = 0
    expiring = []  # (doc_id, path, detail, diagram, sig): removal deferred
    for n, doc_id in enumerate(todo, 1):
        sig = db.execute("SELECT list_sig FROM docs WHERE id=?", (doc_id,)).fetchone()[0]
        try:
            try:
                detail = client.gateway(DETAIL_URL.format(doc_id))
            except ValueError as e:
                raise ValueError(f"detail: {e}") from None
            if not isinstance(detail, dict):
                raise ValueError("detail: empty")
            try:
                diagram = client.gateway(DIAGRAM_URL.format(doc_id))
            except ValueError as e:
                raise ValueError(f"diagram: {e}") from None
            if not isinstance(diagram, dict) or "documentNamesByType" not in diagram:
                raise ValueError("diagram: unexpected response")
        except (urllib.error.URLError, ValueError, TimeoutError, ConnectionError) as e:
            with db:
                db.execute("UPDATE docs SET error=?, fail_runs=fail_runs+1 WHERE id=?", (str(e)[:500], doc_id))
            log(f"  {doc_id}: {e}")
            failed += 1
            continue
        content = (detail.get("documentContent") or {}).get("content") or ""
        expired = (detail.get("effStatus") or {}).get("name", "").strip() == EXPIRED_STATUS
        if expired:
            content = ""
        path = os.path.join(html_dir, f"{doc_id}.html")
        # The full text lives in html/; keep the rest of the payload.
        detail.pop("documentContent", None)
        detail.pop("documentContentEn", None)
        fetched += 1
        if content:
            with open(path + ".tmp", "w", encoding="utf-8") as f:
                f.write(content)
            os.replace(path + ".tmp", path)
        elif expired and os.path.exists(path):
            expiring.append((doc_id, path, detail, diagram, sig))
            continue
        elif os.path.exists(path):
            # the portal answered without a text for a document in force:
            # keep the stored one, fetch it again next run
            empty_kept += 1
            log(f"  {doc_id}: empty full text, the stored one is kept")
            sig = None
        save_fetched(db, doc_id, detail, diagram, sig)
        if n % 100 == 0 or n == len(todo):
            rate = n / max(time.monotonic() - started, 1e-9)
            log(f"fetched {n}/{len(todo)} ({rate:.2f} doc/s, ~{(len(todo) - n) / max(rate, 1e-9) / 3600:.1f} h left)")
    out = {"to_fetch": len(todo), "fetched": fetched, "fetch_failed": failed, "empty_content_kept": empty_kept}
    if len(expiring) > limit and not getattr(args, "allow_mass_expiry", False):
        log(f"HELD: {len(expiring)} documents turned fully expired in one run (limit {limit}): "
            "no full text removed; check the portal, then rerun with --allow-mass-expiry")
        out["mass_expiry_held"] = len(expiring)
        return out
    for doc_id, path, detail, diagram, sig in expiring:
        if os.path.exists(path):
            os.remove(path)
        save_fetched(db, doc_id, detail, diagram, sig)
    out["expired_html_removed"] = len(expiring)
    return out


def full_text_md5(html_dir, doc_id):
    """MD5 of the published full text (the file hash a knowledge base stores),
    "" when the portal has none."""
    try:
        with open(os.path.join(html_dir, f"{doc_id}.html"), "rb") as f:
            content = f.read()
    except OSError:
        return ""
    return hashlib.md5(content).hexdigest() if len(content) >= MIN_HTML_BYTES else ""


def document_row(item, detail, has_html):
    issues = detail.get("documentIssues") or []
    return {
        "id": str(detail.get("id") or item["id"]),
        "title": detail.get("title") or item.get("title") or "",
        "so_ky_hieu": detail.get("docNum") or item.get("docNum") or "",
        "ngay_ban_hanh": vn_date(detail.get("issueDate")),
        "loai_van_ban": (detail.get("docType") or {}).get("name") or "",
        "ngay_co_hieu_luc": vn_date(detail.get("effFrom")),
        "ngay_het_hieu_luc": vn_date(detail.get("effTo")),
        "ngay_dang_cong_bao": vn_date(detail.get("publicDate")),
        "nganh": join_unique(m.get("name") for m in detail.get("documentMajors") or []),
        "linh_vuc": join_unique(f.get("name") for f in detail.get("documentFields") or []),
        "co_quan_ban_hanh": join_unique(i.get("agencyName") for i in issues) or detail.get("agencyName") or "",
        "chuc_danh": join_unique(i.get("jobTitleName") for i in issues),
        "nguoi_ky": join_unique(i.get("personName") for i in issues),
        "pham_vi": "Trung ương" if detail.get("isLw") is not False else "Địa phương",
        "tinh_trang_hieu_luc": (detail.get("effStatus") or {}).get("name") or "",
        "url": f"{SITE}/van-ban/chi-tiet/{item['id']}",
        "has_html": has_html,
        "updated_date": detail.get("updatedDate") or item.get("updatedDate") or "",
    }


def list_row(item, local=False):
    """A document known from the catalogue list only: no signer, field or
    full text."""
    return {
        "id": str(item["id"]),
        "title": item.get("title") or "",
        "so_ky_hieu": item.get("docNum") or "",
        "ngay_ban_hanh": vn_date(item.get("issueDate")),
        "loai_van_ban": (item.get("docType") or {}).get("name") or "",
        "ngay_co_hieu_luc": vn_date(item.get("effFrom")),
        "ngay_het_hieu_luc": vn_date(item.get("effTo")),
        "ngay_dang_cong_bao": vn_date(item.get("publicDate")),
        "co_quan_ban_hanh": item.get("agencyName") or "",
        "pham_vi": "Địa phương" if local else "Trung ương",
        "tinh_trang_hieu_luc": (item.get("effStatus") or {}).get("name") or "",
        "url": f"{SITE}/van-ban/chi-tiet/{item['id']}",
        "has_html": False,
        "metadata_only": True,
        "updated_date": item.get("updatedDate") or "",
    }


def relation_rows(doc_id, diagram):
    """documentNamesByType: doc_id acts on the listed documents;
    documentNamesBySource: the listed documents act on doc_id."""
    for side, outgoing in (("documentNamesByType", True), ("documentNamesBySource", False)):
        for code, docs in (diagram.get(side) or {}).items():
            try:
                label = RELATION_LABELS.get(int(code), f"Loại quan hệ {code}")
            except ValueError:
                label = f"Loại quan hệ {code}"
            for other in docs or []:
                other_id = str(other.get("id") or "")
                if not other_id or other_id == doc_id:
                    continue
                if outgoing:
                    yield doc_id, other_id, label
                else:
                    yield other_id, doc_id, label


def export(db, args):
    out_dir = args.out_dir
    html_dir = os.path.join(out_dir, "html")
    docs = rels = 0
    seen, exported = set(), set()
    with open(os.path.join(out_dir, "documents.jsonl.tmp"), "w", encoding="utf-8") as fd, \
            open(os.path.join(out_dir, "relations.jsonl.tmp"), "w", encoding="utf-8") as fr:
        for doc_id, item, detail, diagram in db.execute(
                "SELECT id, list_item, detail, diagram FROM docs WHERE kept=1 AND detail IS NOT NULL ORDER BY id"):
            detail = json.loads(detail)
            if not args.all_central and not issued_since(detail, args.min_year, unknown=False):
                continue
            digest = full_text_md5(html_dir, doc_id)
            row = document_row(json.loads(item), detail, bool(digest))
            row["html_md5"] = digest
            fd.write(json.dumps(row, ensure_ascii=False) + "\n")
            exported.add(doc_id)
            docs += 1
            for row in relation_rows(doc_id, json.loads(diagram)):
                if row in seen:
                    continue
                seen.add(row)
                fr.write(json.dumps({"doc_id": row[0], "other_doc_id": row[1], "relationship": row[2]},
                                    ensure_ascii=False) + "\n")
                rels += 1
        # Every other central document goes in with its list metadata only,
        # so the catalogue still knows it (an old law someone asks about,
        # the target of a "căn cứ" or "hướng dẫn" edge). Translations are
        # copies of documents already listed. A kept document whose detail
        # failed FETCH_FAILED_RUNS runs in a row and never came is flagged
        # "fetch_failed" (exported even with --no-stubs: it is in scope), so
        # the importer asks another source for its text.
        stubs = fetch_failed = 0
        for doc_id, item, kept, has_detail, fail_runs in db.execute(
                "SELECT id, list_item, kept, detail IS NOT NULL, fail_runs FROM docs ORDER BY id"):
            item = json.loads(item)
            if doc_id in exported or (item.get("docType") or {}).get("name") in STUB_SKIP_TYPES:
                continue
            failed = bool(kept) and not has_detail and fail_runs >= FETCH_FAILED_RUNS
            if args.no_stubs and not failed:
                continue
            row = list_row(item, bool(args.province))
            if failed:
                row["fetch_failed"] = True
                fetch_failed += 1
            fd.write(json.dumps(row, ensure_ascii=False) + "\n")
            stubs += 1
    for name in ("documents.jsonl", "relations.jsonl"):
        os.replace(os.path.join(out_dir, name + ".tmp"), os.path.join(out_dir, name))
    log(f"exported {docs} documents, {stubs} metadata-only documents ({fetch_failed} of them kept but "
        f"failing to fetch for {FETCH_FAILED_RUNS}+ runs) and {rels} relations to {out_dir}")
    return {"exported_documents": docs, "exported_metadata_only": stubs, "exported_fetch_failed": fetch_failed,
            "exported_relations": rels}


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("out_dir")
    ap.add_argument("--min-year", type=int, default=2010)
    ap.add_argument("--all-central", action="store_true", help="keep every central document, no type/year filter")
    ap.add_argument("--delay", type=float, default=0.5, help="seconds between requests (default 0.5)")
    ap.add_argument("--retries", type=int, default=6)
    ap.add_argument("--page-size", type=int, default=GATEWAY_PAGE_MAX,
                    help=f"list rows per page (the gateway serves at most {GATEWAY_PAGE_MAX})")
    ap.add_argument("--limit", type=int, default=0, help="fetch at most N documents this run")
    ap.add_argument("--refetch-all", action="store_true", help="refetch every kept document, changed or not")
    ap.add_argument("--skip-list", action="store_true", help="reuse the stored list, only fetch and export")
    ap.add_argument("--export-only", action="store_true")
    ap.add_argument("--no-stubs", action="store_true",
                    help="export only the kept documents (a fetch_failed one as its list stub), "
                         "not the list metadata of the other central ones")
    ap.add_argument("--province", action="append", default=[], metavar="UNIT_ID",
                    help="crawl local documents of this province (vbpl administrative unit id; repeatable)")
    ap.add_argument("--summary", help="write this run's counts as JSON to this file (the sync's run monitor)")
    ap.add_argument("--max-expired-removals", type=int, default=None, metavar="N",
                    help="remove at most N full texts of newly fully expired documents per run "
                         "(default max(200, 2%% of the documents holding HTML)); more: none is removed")
    ap.add_argument("--allow-mass-expiry", action="store_true",
                    help="remove the full texts of newly expired documents whatever their number (once, by hand)")
    args = ap.parse_args()
    summary = {}

    os.makedirs(args.out_dir, exist_ok=True)
    db = open_state(sqlite3.connect(os.path.join(args.out_dir, "state.sqlite")))
    if not args.export_only:
        client = Client(args.delay, args.retries)
        if not args.skip_list:
            crawl_list(client, db, args)
            # Filters may have changed since the rows were stored.
            with db:
                for doc_id, item in db.execute("SELECT id, list_item FROM docs").fetchall():
                    db.execute("UPDATE docs SET kept=? WHERE id=?",
                               (int(is_kept(json.loads(item), args.min_year, args.all_central, args.province)),
                                doc_id))
        summary.update(crawl_documents(client, db, args))
        log(f"{client.requests} requests")
        summary["requests"] = client.requests
    summary.update(export(db, args))
    kept, done, failed = db.execute(
        "SELECT SUM(kept), SUM(kept AND fetched_sig = list_sig), SUM(kept AND error IS NOT NULL) FROM docs").fetchone()
    log(f"kept {kept or 0}, up to date {done or 0}, last fetch failed {failed or 0}")
    summary.update({"kept": kept or 0, "up_to_date": done or 0, "last_fetch_failed": failed or 0})
    if args.summary:
        try:  # the run monitor's counts never fail a crawl
            with open(args.summary + ".tmp", "w", encoding="utf-8") as f:
                json.dump(summary, f)
            os.replace(args.summary + ".tmp", args.summary)
        except OSError as e:
            log(f"summary {args.summary}: {e}")
    if summary.get("mass_expiry_held"):
        # the export is consistent (the held documents keep their old row and
        # text): the import may run, the run must still end as failed
        log(f"vbpl.vn: {summary['mass_expiry_held']} văn bản cùng chuyển hết hiệu lực toàn bộ trong một lần: "
            "chưa xoá toàn văn, cần kiểm tra (chạy lại với --allow-mass-expiry)")
        return EXIT_HELD
    return 0


if __name__ == "__main__":
    sys.exit(main())
