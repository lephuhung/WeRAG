#!/usr/bin/env python3
"""Read the scanned Party documents of ``plan.jsonl`` with OCR and turn the
good ones into full-text pushes.

Runs after dcs_build.py. For every ``ocr`` entry (a part is a scan):

1. each page of each scanned part is rendered (long side ≤ 2048 px) and read
   by the OCR server (OpenAI-compatible chat API: Chrome Screen AI by
   default, ``DCS_OCR_URL``); text parts are read as dcs_build reads them;
2. the page text is cleaned: the digital-signature stamp ("BỘ CHÍNH TRỊ /
   27-11-2026 15:07:24 +07:00"), file-name footers ("15.QUDTW230.DOC 13")
   and bare page numbers are dropped, lines are joined into paragraphs;
3. one proofreading pass by the spelling model (``DCS_SPELL_URL``, the
   check_spelling contract): only fixes that change diacritics or spacing
   are applied (an OCR error keeps the letters; a rewrite does not);
4. the gate: enough text per page, enough words found in the dictionary of
   the typed Party documents, a readable page everywhere, and the số hiệu
   in the document's header equal to the portal's;
5. a document that passes gets its v1 HTML (``html/``) and becomes case
   ``text`` with ``text_source = "ocr"`` → dcs_push sends it in mode
   ``full``, which also closes its request in the TVPL queue. One that
   fails stays ``ocr`` (catalogue row + queue) with the reason in
   ``entry["ocr"]``.

Results are cached per document (``--cache-dir``), keyed by its parts' files
(path, size, mtime), its số hiệu and date, and the pipeline version: a scheduled run re-applies them in seconds
and only reads new documents (at most ``--max-docs`` per run).

The OCR server down (or ``DCS_OCR_URL=off``) leaves the plan as it is.
"""
from __future__ import annotations

import argparse
import base64
import collections
import hashlib
import html as htmlmod
import json
import os
import re
import sys
import threading
import time
import unicodedata
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # siblings, also under python -I
import dcs_build as bld  # noqa: E402
import dcs_classify as clf  # noqa: E402
import dcs_text as txt  # noqa: E402

# Bump when cleaning, joining, proofreading or the gate change: cached
# documents are read again.
PIPELINE_VERSION = 6

OCR_URL = os.environ.get("DCS_OCR_URL", "http://screenai-ocr:8004/v1").rstrip("/")
OCR_MODEL = os.environ.get("DCS_OCR_MODEL", "screenai-ocr")
SPELL_URL = os.environ.get("DCS_SPELL_URL", "http://10.10.0.240:8001/v1").rstrip("/")
SPELL_MODEL = os.environ.get("DCS_SPELL_MODEL", "spellcheck-gemma4-e4b-v5")
MAX_SIDE_PX = 2048
MAX_DPI = 200

# Gate
MIN_CHARS_PER_PAGE = 300
MIN_DICT_RATE = 0.95
MIN_DICT_WORDS = 1500  # a smaller dictionary is not trusted: vi_quality instead
MIN_VI_QUALITY = 0.9

# The system prompt the spelling model was trained on: a copy of
# config/prompt_templates/spellcheck_review.yaml (test_dcs checks they match).
SPELL_PROMPT = """You proofread Vietnamese administrative documents. You receive numbered paragraphs ("[12] text").

Report ONLY genuine errors:
- misspelled words and typos;
- missing or wrong diacritics that change the word (e.g. "đề nghi" for "đề nghị", "triễn khai" for "triển khai");
- doubled words ("các các");
- punctuation errors (wrong or missing punctuation, a space before a comma or period, a missing space after one).

Do NOT report:
- tone-mark placement variants, which are both accepted (hoà/hòa, thuỷ/thủy, oà/òa, khoẻ/khỏe);
- y/i spelling variants (lí/lý, kĩ/kỹ, mĩ/mỹ);
- headings or lines written in all capitals;
- proper nouns (names of people, places, agencies);
- document numbers and codes (số ký hiệu such as 12/SNV-VP), abbreviations, numbers, dates or legal references;
- style preferences or administrative wording you would phrase differently.

Answer with ONE JSON object and nothing else:
{"findings":[{"paragraph":12,"wrong":"exact erroneous text copied from that paragraph","correct":"the corrected text","reason":"short reason in Vietnamese"}]}

Rules: "wrong" must be copied exactly from the paragraph (a word or a short phrase, not the whole paragraph); "correct" must differ from "wrong"; one finding per error; {"findings":[]} when there is no error."""
SPELL_BATCH = 10

# --------------------------------------------------------------------------
# cleaning

# the signature stamp's time line: "27-11-2026 15:07:24 +07:00" (OCR may read
# the colon of the offset as a dot)
STAMP_TIME_RE = re.compile(r"^\d{1,2}[-/.]\d{1,2}[-/.]\d{4}\s+\d{1,2}:\d{2}(:\d{2})?\s*\+0?7[:.]?00$")
# a typist's file name printed in the header or footer: "15.QUDTW230.DOC 13"
FILE_FOOTER_RE = re.compile(r"^\d*[-._]?[A-Z0-9_\-.]*\.(DOCX?|doc|docx)\b(\s*-?\s*\d{1,3}\s*-?)?$")
PAGE_NO_RE = re.compile(r"^[-–]?\s*\d{1,3}\s*[-–]?$")
UPPER_LINE_MAX = 60
# the signature block starts here (the seal sits on it)
# (matched without diacritics: OCR reads "Nơi nhân", "TAM BỘ CHÍNH TRỊ")
SIGN_BLOCK_RE = re.compile(r"^(Noi nhan\b|NOI NHAN\b|T/M\b|TM\.?\s|TAM\s|K/T\b|KT\.\s)")
# an article heading as the OCR text shows it: "Điều 5. Tên điều" (the dot
# is required: "Điều 5 Quy định này…" is a citation that wrapped)
OCR_ARTICLE_RE = re.compile(r"^(?:Điều|ĐIỀU|Ðiều)\s+(\d{1,3})\s*\.\s*\S")


def is_upper_line(s: str) -> bool:
    letters = [c for c in s if c.isalpha()]
    return bool(letters) and all(c.isupper() for c in letters)


def clean_page(text: str) -> list[str]:
    """The page's lines without the signature stamp, file-name footers and
    one bare page number at the top and at the bottom."""
    lines = [re.sub(r"^#+\s*", "", ln).replace("**", "").strip() for ln in text.replace("\r", "").split("\n")]
    lines = [ln for ln in lines if ln]
    drop = set()
    for i, ln in enumerate(lines[:12]):
        if STAMP_TIME_RE.match(ln):
            drop.add(i)
            # the signer's name above the time, once or twice (signature
            # field + its caption), upper case and short
            for j in (i - 1, i - 2):
                if j >= 0 and j not in drop and is_upper_line(lines[j]) and len(lines[j]) <= UPPER_LINE_MAX \
                        and not re.search(r"\d", lines[j]) and "ĐẢNG CỘNG SẢN" not in lines[j].upper() \
                        and "TRUNG ƯƠNG" not in lines[j].upper():
                    drop.add(j)
    for i in range(min(3, len(lines))):
        if FILE_FOOTER_RE.match(lines[i]):
            drop.add(i)
    for i in range(max(0, len(lines) - 3), len(lines)):
        if FILE_FOOTER_RE.match(lines[i]):
            drop.add(i)
    left = [i for i in range(len(lines)) if i not in drop]
    for i in {left[0], left[-1]} if left else ():  # the page number: first or last line only
        if PAGE_NO_RE.match(lines[i]):
            drop.add(i)
    return [ln for i, ln in enumerate(lines) if i not in drop]


def drop_seal_noise(lines: list[str]) -> list[str]:
    """The signature block of the main part (from "Nơi nhận" / "T/M" on): the
    red seal's ring text comes out as stray fragments ("CÔNG", "DAN", "AM").
    There, lines with fewer than four letters, or one short word in capitals,
    are dropped. No signature block found: nothing is dropped."""
    start = next((i for i in range(max(0, len(lines) - 40), len(lines)) if SIGN_BLOCK_RE.match(strip_marks(lines[i]))),
                 None)
    if start is None:
        return lines

    def noise(ln: str) -> bool:
        letters = sum(c.isalpha() for c in ln)
        return letters < 4 or (is_upper_line(ln) and " " not in ln.strip() and len(ln.strip()) <= 8)
    return lines[:start] + [ln for ln in lines[start:] if not noise(ln)]


def degenerate(text: str) -> bool:
    """A page the OCR looped on: many lines, few distinct ones."""
    lines = [ln.strip() for ln in text.split("\n") if ln.strip()]
    if len(lines) < 12:
        return False
    c = collections.Counter(lines)
    return len(c) <= len(lines) // 4 or c.most_common(1)[0][1] >= 8 * max(1, len(lines) // len(c))


def starts_paragraph(ln: str) -> bool:
    if re.match(r"^(?:Điều|ĐIỀU|Ðiều)\s+\d", ln):
        return bool(OCR_ARTICLE_RE.match(ln))  # "Điều 5 Quy định này…" wrapped: goes on
    return bool(txt.NEW_PARA_RE.match(ln))


def join_lines(lines: list[str]) -> list[str]:
    """Paragraphs from the OCR lines of all pages (in order): a line goes on
    the previous one unless it starts an item, either is a heading in capitals,
    or the previous one ends a sentence."""
    out: list[str] = []
    for ln in lines:
        if out:
            prev = out[-1]
            if not (starts_paragraph(ln) or prev.endswith((".", ":", ";", "!", "?"))
                    or is_upper_line(ln) or is_upper_line(prev) or OCR_ARTICLE_RE.match(prev)
                    or bld.CHAPTER_RE.match(prev)):
                out[-1] = prev + " " + ln
                continue
        out.append(ln)
    return out


def articles_in_order(pars: list[str]) -> bool:
    """The article headings of an OCR text are 1, 2, 3… (none is fine; a new
    run from 1 is fine: a Quyết định and the Quy chế it issues). A
    misread or a citation taken for a heading breaks the order: then the
    text is built without Điều/Khoản ids rather than with wrong ones."""
    expected = 1
    for p in pars:
        if bld.ARTICLE_RE.match(p):
            m = OCR_ARTICLE_RE.match(p)
            if not m:
                return False
            n = int(m.group(1))
            if n == expected:
                expected += 1
            elif n == 1 and expected > 1:
                expected = 2  # a Quyết định's articles, then its Quy chế's from 1
            else:
                return False
    return True


# --------------------------------------------------------------------------
# proofreading

def strip_marks(s: str) -> str:
    s = unicodedata.normalize("NFD", s.replace("đ", "d").replace("Đ", "D"))
    return "".join(c for c in s if unicodedata.category(c) != "Mn")


def safe_fix(wrong: str, correct: str) -> bool:
    """An OCR misreading keeps the letters: the fix may change diacritics,
    spacing or a doubled word's repetition, nothing else; no codes, no word
    in capitals (abbreviations, headings)."""
    if not wrong or not correct or wrong == correct or re.search(r"\d", wrong + correct):
        return False
    if any(sum(c.isalpha() for c in w) >= 2 and is_upper_line(w) for w in wrong.split()):
        return False
    a, b = strip_marks(wrong), strip_marks(correct)
    if a == b:
        return True
    squash = lambda s: re.sub(r"\s+", "", s)  # noqa: E731
    if squash(wrong) == squash(correct):  # "sau :" → "sau:"
        return True
    w = wrong.split()
    return len(w) == 2 and w[0] == w[1] and correct.strip() == w[0]  # "các các" → "các"


def fix_positions(par: str, wrong: str, reported: int = 1) -> list[int]:
    """Where the fix applies: ``wrong`` as whole words (not inside a code
    such as 231-QĐ/TW), as many times in the paragraph as the model reported
    it (once reported but twice there: which one is not known), and a
    capitalised word only at the paragraph's start (a name is not
    proofread). []: skip the fix."""
    pat = re.compile(r"(?<![\w\-/])" + re.escape(wrong) + r"(?![\w\-/])")
    hits = [m.start() for m in pat.finditer(par)]
    if not hits or len(hits) != reported:
        return []
    if any(w[:1].isupper() for w in wrong.split()) and hits != [0]:
        return []
    return hits


class Down(Exception):
    """The OCR or spelling server stopped answering: stop reading this run."""


class Breaker:
    """Consecutive transport failures of one server; open after a few."""

    def __init__(self, name: str, limit: int = 3):
        self.name, self.limit, self.fails = name, limit, 0
        self.lock = threading.Lock()

    def ok(self):
        with self.lock:
            self.fails = 0

    def failed(self, err):
        with self.lock:
            self.fails += 1
            if self.fails >= self.limit:
                raise Down(f"{self.name}: {err}")

    def check(self):
        if self.fails >= self.limit:
            raise Down(f"{self.name}: stopped answering")


OCR_BREAKER = Breaker("OCR server")
SPELL_BREAKER = Breaker("spelling model")


def post_json(url: str, body: dict, timeout: int) -> dict:
    req = urllib.request.Request(url, json.dumps(body).encode(), {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.load(r)


TRANSPORT = (urllib.error.URLError, TimeoutError, ConnectionError, OSError)


def spell_batch(batch: list[tuple[int, str]]) -> list[dict] | None:
    """Findings for one batch; None when the model gave nothing usable (a
    truncated or broken answer is not retried: temperature 0 repeats it)."""
    SPELL_BREAKER.check()
    user = "\n".join(f"[{i}] {t}" for i, t in batch)
    body = {"model": SPELL_MODEL, "temperature": 0, "max_tokens": 2048,
            "messages": [{"role": "system", "content": SPELL_PROMPT}, {"role": "user", "content": user}]}
    for attempt in range(2):
        try:
            ans = post_json(SPELL_URL + "/chat/completions", body, 60)
        except urllib.error.HTTPError as e:
            if e.code < 500:
                return None  # e.g. context too long: this batch only
            SPELL_BREAKER.failed(e)
            time.sleep(2)
            continue
        except TRANSPORT as e:
            SPELL_BREAKER.failed(e)
            time.sleep(2)
            continue
        except ValueError:
            return None  # a 200 that is not JSON
        SPELL_BREAKER.ok()
        try:
            c = ans["choices"][0]["message"]["content"] or ""
            c = c[c.find("{"):c.rfind("}") + 1]
            found = json.loads(c).get("findings") if c else []
        except (KeyError, IndexError, TypeError, AttributeError, ValueError):
            return None
        return [f for f in (found or []) if isinstance(f, dict)] if isinstance(found, (list, type(None))) else None
    return None


def run_all(fn, items: list, workers: int) -> list:
    """fn over items in a thread pool; the first exception cancels what has
    not started and is raised."""
    ex = ThreadPoolExecutor(workers)
    try:
        return list(ex.map(fn, items))
    finally:
        ex.shutdown(wait=True, cancel_futures=True)


def proofread(pars: list[str], workers: int) -> tuple[list[str], list[str], int]:
    """The paragraphs after one proofreading pass, the applied fixes and how
    many batches got no usable answer."""
    idx = [(i, p) for i, p in enumerate(pars) if len(p) > 15 and not is_upper_line(p)]
    batches = [idx[k:k + SPELL_BATCH] for k in range(0, len(idx), SPELL_BATCH)]
    results = run_all(spell_batch, batches, workers)
    out = list(pars)
    applied = []
    for batch, found in zip(batches, results):
        allowed = {i for i, _ in batch}
        pairs = collections.Counter()
        for f in found or []:
            i, w, c = f.get("paragraph"), str(f.get("wrong") or ""), str(f.get("correct") or "")
            if isinstance(i, int) and i in allowed and safe_fix(w, c):
                pairs[(i, w, c)] += 1
        for (i, w, c), n in pairs.items():
            hits = fix_positions(out[i], w, n)
            for pos in reversed(hits):
                out[i] = out[i][:pos] + c + out[i][pos + len(w):]
            applied.extend([f"{w} → {c}"] * len(hits))
    return out, applied, sum(r is None for r in results)


# --------------------------------------------------------------------------
# OCR

def ocr_page(png: bytes) -> str:
    OCR_BREAKER.check()
    body = {"model": OCR_MODEL, "temperature": 0, "max_tokens": 4096,
            "messages": [{"role": "user", "content": [
                {"type": "image_url", "image_url": {"url": "data:image/png;base64," + base64.b64encode(png).decode()}},
                {"type": "text", "text": "OCR:"}]}]}
    last = None
    for attempt in range(2):
        try:
            t = post_json(OCR_URL + "/chat/completions", body, 120)["choices"][0]["message"]["content"] or ""
        except urllib.error.HTTPError as e:
            if e.code < 500:
                raise RuntimeError(f"OCR refused the page: HTTP {e.code}") from e  # this document
            last = e
            OCR_BREAKER.failed(e)
            time.sleep(2)
            continue
        except (KeyError, IndexError, TypeError, ValueError) as e:
            raise RuntimeError(f"OCR answer: {e}") from e
        except TRANSPORT as e:
            last = e
            OCR_BREAKER.failed(e)
            time.sleep(2)
            continue
        OCR_BREAKER.ok()
        if t.strip() or attempt:
            return t
        # an empty answer may be a hiccup: ask once more (a blank page stays blank)
    # this page failed twice: the document's failure, unless the server is
    # gone (the breaker, or main's probe, says so)
    raise RuntimeError(f"OCR failed on a page: {last}")


def page_tag() -> str:
    return re.sub(r"[^\w.\-]+", "_", f"{OCR_MODEL}_{MAX_SIDE_PX}_{MAX_DPI}")


def ocr_pages(data: bytes, page_dir: str, workers: int) -> list[str]:
    """The OCR text of every page, cached by the file's bytes, the engine and
    the rendering (not by the pipeline version: cleaning changes reuse it).
    Empty answers are not cached. Pages are rendered only when not cached."""
    import pymupdf
    if clf.sniff(data) != "pdf":
        raise ValueError("OCR reads PDF parts only")
    sha = hashlib.sha256(data).hexdigest()
    d = os.path.join(page_dir, sha[:2])
    os.makedirs(d, exist_ok=True)
    doc = pymupdf.open(stream=data, filetype="pdf")
    paths = [os.path.join(d, f"{sha}_{n}_{page_tag()}.txt") for n in range(1, len(doc) + 1)]
    lock = threading.Lock()

    def one(i: int) -> str:
        if os.path.exists(paths[i]):
            with open(paths[i], encoding="utf-8") as f:
                return f.read()
        with lock:  # a pymupdf document is not thread-safe
            pg = doc[i]
            r = pg.rect
            dpi = max(72, min(MAX_DPI, int(MAX_SIDE_PX / max(r.width, r.height, 1) * 72)))
            png = pg.get_pixmap(dpi=dpi).tobytes("png")
        t = ocr_page(png)
        if t.strip():
            write_atomic(paths[i], t)
        return t
    return run_all(one, list(range(len(doc))), workers)


def part_bytes(p: dict) -> bytes:
    with open(p["path"], "rb") as f:
        data = f.read()
    if p.get("member"):
        data = bld.archive_member(data, p["member"])
    return data


def server_up(url: str) -> bool:
    if url.lower() in ("", "off"):
        return False
    try:
        with urllib.request.urlopen(url + "/models", timeout=10) as r:
            return r.status == 200
    except Exception:  # noqa: BLE001
        return False


def ocr_server_up() -> bool:
    return server_up(OCR_URL)


# --------------------------------------------------------------------------
# gate

def syllable_dictionary(build_dir: str, entries: list[dict]) -> set[str]:
    """Words of the typed (not OCR) Party documents, seen at least twice."""
    c = collections.Counter()
    for e in entries:
        if e.get("case") != "text" or not e.get("html") or e.get("text_source") == "ocr":
            continue
        try:
            with open(os.path.join(build_dir, e["html"]), encoding="utf-8") as f:
                t = htmlmod.unescape(re.sub(r"<[^>]+>", " ", f.read()))
        except OSError:
            continue
        c.update(re.findall(r"[^\W\d_]+", unicodedata.normalize("NFC", t.lower())))
    return {w for w, n in c.items() if n >= 2}


def dict_rate(text: str, words: set[str]) -> float:
    toks = re.findall(r"[^\W\d_]+", unicodedata.normalize("NFC", text.lower()))
    if not toks:
        return 0.0
    return round(sum(t in words for t in toks) / len(toks), 4)


def rec_text(blocks: list) -> str:
    return "\n".join(v if k == "p" else "\n".join(" ".join(r) for r in v) for k, v in blocks)


def head_of(blocks: list) -> str:
    # OCR keeps the header's capitals and sometimes drops the hook: "SỐ", "Sô"
    head = " ".join(rec_text(blocks[:40]).split("\n"))
    return re.sub(r"(?<!\w)(SỐ|SÔ|Sô|Sồ|Sổ)(?!\w)", "Số", head)


def names_number(blocks: list, number: str) -> int:
    """How surely the part's header is the document numbered ``number``:
    2 the header's "Số …" is it, 1 the header pattern read no number but
    "Số" + the number is there (OCR noise around it), 0 not (another number,
    a phụ lục, or the number only cited: "thực hiện Quy định số 231-QĐ/TW")."""
    head = head_of(blocks)
    if bld.APPENDIX_HEAD_RE.search(head[:60]):
        return 0
    own = bld.identity_from_text(head)
    key = bld.number_key(number)
    if own.get("number"):
        return 2 if bld.number_key(own["number"]) == key else 0
    # right after the header's "Số" (spaces allowed inside the number), not
    # inside a longer number ("31-KL/TW" in "131-KL/TW")
    h = unicodedata.normalize("NFC", head[:900]).replace("Ð", "Đ").replace("Đ", "D")
    pat = r"(?<!\w)Số\W{0,3}" + r"\s*".join(map(re.escape, key)) + r"(?![0-9A-Za-z])"
    return 1 if re.search(pat, h, re.I) else 0


# --------------------------------------------------------------------------

def same_text(a: str, b: str) -> bool:
    """Two copies of one document: similar length, and the openings' words
    nearly all in the same order."""
    import difflib
    la, lb = len(a.split()), len(b.split())
    if min(la, lb) < 30 or min(la, lb) / max(la, lb) < 0.8:
        return False
    wa, wb = a.split()[:600], b.split()[:600]
    return difflib.SequenceMatcher(None, wa, wb, autojunk=False).ratio() >= 0.85


def doc_key(entry: dict, spell: bool) -> str:
    """The pipeline, the document's số hiệu and date (they pick the main
    part) and the parts' files (path, size, modification time: the crawl
    cache never rewrites a file in place)."""
    md = entry["metadata"]
    h = hashlib.sha256(f"v{PIPELINE_VERSION}|{OCR_MODEL}|{page_tag()}|{SPELL_MODEL if spell else '-'}|"
                       f"{md.get('doc_number')}|{md.get('issue_date')}".encode())
    for p in entry["parts"]:
        st = os.stat(p["path"])
        h.update(f"|{p['path']}|{p.get('member') or ''}|{st.st_size}|{st.st_mtime_ns}|{p.get('need')}".encode())
    return h.hexdigest()[:32]


def read_document(entry: dict, ocr_workers: int, spell_workers: int, spell: bool, page_dir: str,
                  words: set[str]) -> dict:
    """OCR + clean + proofread one document. Returns the cache record:
    {"parts": [{"name", "source": text|ocr, "blocks": [["p", text] | ["table", rows]]}…],
    "pages", "bad_pages", "fixes", "chars", "duplicates", "unspelled", "dict_rate"}."""
    number = entry["metadata"]["doc_number"]
    parts: list[dict] = []
    dups: list[str] = []
    for p in entry["parts"]:
        data = part_bytes(p)
        blocks, scanned = txt.blocks_of(clf.sniff(data), data) if p.get("need") == "text" else ([], [1])
        if not scanned:
            cur = {"name": p["name"], "source": "text", "blocks": [list(b) for b in blocks], "pages": 0, "bad": []}
        else:  # a scan, or a text PDF with scanned pages: the whole part by OCR
            texts = ocr_pages(data, page_dir, ocr_workers)
            lines, bad = [], []
            for n, t in enumerate(texts, 1):
                cl = clean_page(t)
                if degenerate(t) or (len("".join(cl)) < 40 and n < len(texts)):
                    bad.append(f"{p['name']}#{n}")
                lines.extend(cl)
            cur = {"name": p["name"], "source": "ocr", "blocks": [["p", x] for x in join_lines(lines)],
                   "lines": lines, "pages": len(texts), "bad": bad}
        # the portal often lists the signed scan and an unsigned copy (or the
        # Word file) of the same document: one copy, the typed one if any
        twin = next((q for q in parts if same_text(rec_text(q["blocks"]), rec_text(cur["blocks"]))), None)
        if twin:
            if twin["source"] == "ocr" and cur["source"] == "text":
                dups.append(f"{twin['name']} = {cur['name']}")
                parts[parts.index(twin)] = cur
            else:
                dups.append(f"{cur['name']} = {twin['name']}")
            continue
        parts.append(cur)
    # the main part is the one whose header carries the số hiệu (a scan has
    # no text head at classification time: portal order decided)
    scores = [names_number(q["blocks"], number) for q in parts]
    main_i = max(range(len(parts)), key=lambda i: (scores[i], -i)) if parts and max(scores) else None
    if main_i:
        parts.insert(0, parts.pop(main_i))
    if parts and parts[0]["source"] == "ocr":
        # the seal sits on the main part's signature block (on lines: a lower
        # case fragment is glued to its neighbour once lines are joined)
        parts[0]["blocks"] = [["p", x] for x in join_lines(drop_seal_noise(parts[0]["lines"]))]
    fixes, unspelled = [], 0
    if spell:
        for q in parts:
            if q["source"] != "ocr" or not q["blocks"]:
                continue
            pars, f, u = proofread([v for _, v in q["blocks"]], spell_workers)
            q["blocks"] = [["p", x] for x in pars]
            fixes.extend(f)
            unspelled += u
    text = "\n".join(rec_text(q["blocks"]) for q in parts)
    return {"parts": [{"name": q["name"], "source": q["source"], "blocks": q["blocks"]} for q in parts],
            "pages": sum(q["pages"] for q in parts), "bad_pages": [b for q in parts for b in q["bad"]],
            "fixes": fixes, "chars": sum(len(rec_text(q["blocks"])) for q in parts if q["source"] == "ocr"),
            "duplicates": dups, "unspelled": unspelled,
            "dict_rate": dict_rate(text, words) if len(words) >= MIN_DICT_WORDS else None,
            "vi_quality": clf.vi_quality(text)}


# an article heading the OCR glued to the end of the previous paragraph:
# "… trong Đảng. Điều 2. Mục đích, yêu cầu"
GLUED_ARTICLE_RE = re.compile(r"(?<=[.;:])\s+(?=(?:Điều|ĐIỀU)\s+(\d{1,3})\s*\.\s*\S)")


def split_glued_articles(pars: list[str]) -> list[str]:
    """Split a paragraph where the next article's heading (the number after
    the last one seen) follows a sentence end inside it."""
    out: list[str] = []
    last = 0
    for p in pars:
        rest = p
        while True:
            m = OCR_ARTICLE_RE.match(rest)
            if m:
                last = int(m.group(1))
            cut = next((g for g in GLUED_ARTICLE_RE.finditer(rest) if int(g.group(1)) == last + 1), None)
            if not cut:
                out.append(rest)
                break
            out.append(rest[:cut.start()])
            rest = rest[cut.end():]
    return out


def page_ink(doc, page: int) -> float:
    """Share of non-white pixels of a page at 72 dpi. Measured on the Party
    scans: blank sheets ≤ 0.00006, the sparsest content (a form of dotted
    lines) ≥ 0.02."""
    import pymupdf
    s = doc[page - 1].get_pixmap(dpi=72, colorspace=pymupdf.csGRAY).samples
    return sum(1 for b in s if b < 200) / max(1, len(s))


BLANK_INK = 0.001


def finalize(entry: dict, rec: dict, page_dir: str) -> dict:
    """The cached record made ready for the gate and the HTML (cheap, so a
    cached record does not need a new OCR or proofreading pass when this
    improves): glued article headings split; a page the OCR answered empty
    (empty answers are never cached) that is a blank sheet is not misread.
    A page with text that was bad (looped, too short) stays bad."""
    out = dict(rec)
    parts = [dict(q) for q in rec["parts"]]
    if parts and parts[0]["source"] == "ocr":
        parts[0]["blocks"] = [["p", x] for x in split_glued_articles([v for _, v in parts[0]["blocks"]])]
    out["parts"] = parts
    files = {p["name"]: p for p in entry["parts"]}
    opened: dict = {}
    bad = []
    for b in rec["bad_pages"]:
        name, _, n = b.rpartition("#")
        p = files.get(name)
        try:
            if p and n.isdigit():
                if name not in opened:
                    import pymupdf
                    data = part_bytes(p)
                    sha = hashlib.sha256(data).hexdigest()
                    opened[name] = (sha, pymupdf.open(stream=data, filetype="pdf"))
                sha, doc = opened[name]
                cached = os.path.join(page_dir, sha[:2], f"{sha}_{n}_{page_tag()}.txt")
                if not os.path.exists(cached) and page_ink(doc, int(n)) < BLANK_INK:
                    continue  # answered empty and a blank sheet (back of a page, separator)
        except Exception:  # noqa: BLE001
            pass
        bad.append(b)
    out["bad_pages"] = bad
    return out


def gate(entry: dict, rec: dict) -> tuple[bool, dict]:
    md = entry["metadata"]
    info = {"engine": OCR_MODEL, "spell_model": SPELL_MODEL if rec.get("spelled") else "", "pages": rec["pages"],
            "chars": rec["chars"], "fixes": len(rec["fixes"])}
    reasons = []
    if not rec["parts"]:
        reasons.append("không có chữ")
    if rec["pages"] and rec["chars"] / rec["pages"] < MIN_CHARS_PER_PAGE:
        reasons.append(f"ít chữ: {rec['chars'] // max(1, rec['pages'])} ký tự/trang")
    if rec["bad_pages"]:
        reasons.append("trang đọc lỗi: " + ", ".join(rec["bad_pages"][:5]))
    if rec.get("dict_rate") is not None:
        info["dict_rate"] = rec["dict_rate"]
        if rec["dict_rate"] < MIN_DICT_RATE:
            reasons.append(f"nhiều từ lạ: {rec['dict_rate']:.3f} < {MIN_DICT_RATE}")
    else:
        info["vi_quality"] = rec["vi_quality"]
        if rec["vi_quality"] < MIN_VI_QUALITY:
            reasons.append(f"chữ không giống tiếng Việt: {rec['vi_quality']}")
    if rec["parts"]:
        # the identity: the header must name the portal's số hiệu, and its
        # date (when read) must be the portal's (Party numbers repeat by term)
        main = rec["parts"][0]["blocks"]
        if not names_number(main, md["doc_number"]):
            own = bld.identity_from_text(head_of(main))
            reasons.append(f"số hiệu trên trang {md['doc_number']}, trong bản OCR "
                           + (own["number"] if own.get("number") else "không thấy số hiệu"))
        own = bld.identity_from_text(head_of(main))
        if own.get("issued") and own["issued"] != md.get("issue_date"):
            reasons.append(f"ngày trên trang {md.get('issue_date')}, trong bản OCR {own['issued']}")
        # the server takes "Điều N." lines only as a v1 structure: articles
        # out of order (one misread) would be refused, and wrong ids are worse
        if rec["parts"][0]["source"] == "ocr" and not articles_in_order([v for k, v in main if k == "p"]):
            reasons.append("số Điều không liền nhau (đọc sai một tiêu đề Điều)")
    if reasons:
        info["held"] = reasons
    return not reasons, info


def draft_markdown(rec: dict, pages: dict | None = None) -> str:
    """The record's text for a review draft: paragraphs, a table row per line
    (cells by " | "), a phụ lục after its main part; "<!-- page N -->" before
    the block where page N of the merged PDF starts (pages: (part, block) →
    N), which the draft editor shows as page marks."""
    out = []
    for pi, part in enumerate(rec["parts"]):
        for bi, (k, v) in enumerate(part["blocks"]):
            if pages and (pi, bi) in pages:
                out.append(f"<!-- page {pages[(pi, bi)]} -->")
            out.append(v if k == "p" else "\n".join(" | ".join(c.strip() for c in row) for row in v))
    return "\n\n".join(x for x in out if x.strip()) + "\n"


def draft_parts(entry: dict, names: list[str]) -> list[dict]:
    """The entry's parts for the given names, in that order (each part used
    once: two portals may list files of the same name)."""
    left = list(entry["parts"])
    out = []
    for n in names:
        p = next((q for q in left if q["name"] == n), None)
        if p:
            left.remove(p)
            out.append(p)
    return out


def _norm(s: str) -> str:
    return re.sub(r"[^0-9a-z]+", "", strip_marks(s).lower())


def page_starts(entry: dict, rec: dict, page_dir: str) -> dict:
    """(part, block) → page of the merged PDF (draft_parts order) where the
    block starts: an OCR part's blocks found in its cached page texts (in
    order, by their opening letters without marks), a typed part's first
    block at its first page."""
    import pymupdf
    marks: dict = {}
    offset = 0
    for pi, (part, p) in enumerate(zip(rec["parts"], draft_parts(entry, [q["name"] for q in rec["parts"]]))):
        try:
            data = part_bytes(p)
            n = len(pymupdf.open(stream=data, filetype="pdf")) if clf.sniff(data) == "pdf" else 0
        except Exception:  # noqa: BLE001
            n, data = 0, b""
        if part["source"] == "ocr" and n:
            sha = hashlib.sha256(data).hexdigest()
            texts = []
            for i in range(1, n + 1):
                f = os.path.join(page_dir, sha[:2], f"{sha}_{i}_{page_tag()}.txt")
                texts.append(_norm(open(f, encoding="utf-8").read()) if os.path.exists(f) else "")
            cur = -1
            for bi, (k, v) in enumerate(part["blocks"]):
                key = _norm(v if k == "p" else "")[:30]
                if len(key) < 8:
                    continue
                j = next((j for j in range(max(cur, 0), n) if key in texts[j]), None)
                if j is not None and j != cur:
                    marks[(pi, bi)] = offset + j + 1
                    cur = j
        elif part["blocks"]:
            marks[(pi, 0)] = offset + 1
        offset += n
    return marks


def write_draft(entry: dict, rec: dict, info: dict, build_dir: str, page_dir: str) -> None:
    """A held document's reading for SuperAdmin review: the text with page
    marks (drafts/), the parts it was read from in that order (no duplicate
    copy) and why it was held."""
    sid = entry["metadata"]["source_doc_id"]
    os.makedirs(os.path.join(build_dir, "drafts"), exist_ok=True)
    name = os.path.join("drafts", re.sub(r"[^\w.\-]+", "_", sid) + ".md")
    write_atomic(os.path.join(build_dir, name), draft_markdown(rec, page_starts(entry, rec, page_dir)))
    info["draft"] = name
    info["draft_parts"] = [q["name"] for q in rec["parts"]]
    info["engine_label"] = f"{OCR_MODEL} + {SPELL_MODEL}" if rec.get("spelled") else OCR_MODEL


def write_atomic(path: str, text: str) -> None:
    # a temp name of its own: the scheduled sync and a manual run may write
    # the same page at once
    tmp = f"{path}.{os.getpid()}.{threading.get_ident()}.part"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(text)
    os.replace(tmp, path)


def to_text_entry(entry: dict, rec: dict, info: dict, build_dir: str) -> None:
    md = entry["metadata"]
    blocks = [[(k, v) for k, v in part["blocks"]] for part in rec["parts"]]
    main_blocks, apps = blocks[0], [(part["name"], b) for part, b in zip(rec["parts"][1:], blocks[1:])]
    prefix = f"{bld.SOURCE}-{md['source_doc_id']}"
    html, report = bld.build_html(md.get("title") or md["doc_number"], prefix, main_blocks, apps)
    name = re.sub(r"[^\w.\-]+", "_", md["source_doc_id"]) + ".html"
    write_atomic(os.path.join(build_dir, "html", name), html)
    entry["case"], entry["why"] = "text", "đọc từ bản scan bằng OCR"
    entry["text_source"] = "ocr"
    entry["html"] = os.path.join("html", name)
    entry["report"] = report
    entry["quality"] = bld.text_quality(main_blocks)
    entry["ocr"] = info


MAX_ATTEMPTS = 3  # a document that fails this many reads waits for its files to change


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("build_dir")
    ap.add_argument("--cache-dir", required=True, help="OCR results per document (docs/) and per page (pages/)")
    ap.add_argument("--max-docs", type=int, default=0, help="read at most N new documents this run (0: all)")
    ap.add_argument("--only", action="append", default=[], help="source_doc_id or số hiệu (repeatable)")
    ap.add_argument("--ocr-workers", type=int, default=2)
    ap.add_argument("--spell-workers", type=int, default=3)
    ap.add_argument("--no-spell", action="store_true")
    ap.add_argument("--verbose", action="store_true", help="a line for every document, cached ones too")
    ap.add_argument("--dry-run", action="store_true", help="read and report, do not rewrite plan.jsonl")
    a = ap.parse_args(argv)
    spell = not a.no_spell
    plan_path = os.path.join(a.build_dir, "plan.jsonl")
    with open(plan_path, encoding="utf-8") as f:
        entries = [json.loads(ln) for ln in f if ln.strip()]
    todo = [e for e in entries if e["case"] == "ocr" and e.get("parts")
            and all(p.get("path") for p in e["parts"])]
    if a.only:
        want = set(a.only)
        todo = [e for e in todo if e["metadata"]["source_doc_id"] in want or e["metadata"]["doc_number"] in want]
    up = ocr_server_up()
    if not up:
        print(f"ocr: server {OCR_URL or 'off'} not reachable: only cached documents are applied", file=sys.stderr)
    os.makedirs(os.path.join(a.cache_dir, "docs"), exist_ok=True)
    os.makedirs(os.path.join(a.build_dir, "html"), exist_ok=True)
    words = syllable_dictionary(a.build_dir, entries)
    stats = collections.Counter()
    new = 0
    for e in todo:
        md = e["metadata"]
        sid = md["source_doc_id"]
        cpath = os.path.join(a.cache_dir, "docs", re.sub(r"[^\w.\-]+", "_", sid) + ".json")
        try:
            key = doc_key(e, spell)
            old = None
            if os.path.exists(cpath):
                with open(cpath, encoding="utf-8") as f:
                    old = json.load(f)
                if old.get("key") != key:
                    old = None
            rec = old if old and "parts" in old else None
            if rec is None:
                attempts = (old or {}).get("failed", 0)
                if attempts >= MAX_ATTEMPTS:
                    stats["given_up"] += 1
                    e["ocr"] = {"held": [f"đọc lỗi {attempts} lần: {(old or {}).get('error', '')}"[:200]]}
                    continue
                if not up or (a.max_docs and new >= a.max_docs):
                    stats["waiting"] += 1
                    continue
                new += 1
                t0 = time.time()
                try:
                    rec = read_document(e, a.ocr_workers, a.spell_workers, spell, os.path.join(a.cache_dir, "pages"),
                                        words)
                except Exception as ex:  # noqa: BLE001
                    # a server gone is nobody's fault: stop reading this run;
                    # both answering: the document failed (a strike)
                    OCR_BREAKER.ok()
                    SPELL_BREAKER.ok()
                    if not ocr_server_up() or (spell and not server_up(SPELL_URL)):
                        print(f"ocr: {ex}: a server stopped answering, no more reads this run", file=sys.stderr)
                        stats["waiting"] += 1
                        up = False
                        continue
                    stats["failed"] += 1
                    print(f"ocr fail {md['doc_number']:18} ({sid}): {ex}", file=sys.stderr)
                    write_atomic(cpath, json.dumps({"key": key, "failed": attempts + 1, "error": str(ex)[:300]},
                                                   ensure_ascii=False))
                    continue
                rec.update(key=key, spelled=spell, seconds=round(time.time() - t0, 1))
                write_atomic(cpath, json.dumps(rec, ensure_ascii=False))
                fresh = True
            else:
                fresh = False
            rec = finalize(e, rec, os.path.join(a.cache_dir, "pages"))
            ok, info = gate(e, rec)
            if fresh or not ok or a.verbose:
                print(f"ocr {'ok  ' if ok else 'held'} {md['doc_number']:18} {md['issue_date']} "
                      f"pages {rec['pages']:3} fixes {len(rec['fixes']):3} "
                      + " ".join(f"{k}={info[k]}" for k in ("dict_rate", "vi_quality") if k in info)
                      + ("" if ok else " — " + "; ".join(info["held"])), file=sys.stderr)
            if ok:
                if not a.dry_run:
                    to_text_entry(e, rec, info, a.build_dir)
                stats["text"] += 1
            else:
                if rec["parts"] and not a.dry_run:
                    # for review instead of the TVPL queue
                    write_draft(e, rec, info, a.build_dir, os.path.join(a.cache_dir, "pages"))
                e["ocr"] = info
                stats["held"] += 1
        except Exception as ex:  # noqa: BLE001  one document never fails the run
            stats["error"] += 1
            print(f"ocr error {md.get('doc_number', '?')} ({sid}): {ex}", file=sys.stderr)
    if not a.dry_run:
        write_atomic(plan_path, "".join(json.dumps(e, ensure_ascii=False) + "\n" for e in entries))
    print(f"ocr: {len(todo)} scanned documents, new {new}: " + ", ".join(f"{k} {v}" for k, v in stats.most_common()),
          file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
