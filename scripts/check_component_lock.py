#!/usr/bin/env python3
"""Mirror of Agent24's ComponentLock::parse (schema 2, lock.rs on origin/ab/ui) for a pre-publish check.

Agent24 still runs its real parser; this catches a wrong lock before it is uploaded.
"""

from __future__ import annotations

import json
import re
import sys
from typing import Any, Callable
from urllib.parse import urlsplit

MAX_ARCHIVE_BYTES = 512 * 1024 * 1024  # agent24-components download.rs
SEMVER = r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
RUN_VARS = ("{port}", "{data_dir}", "{content_files}")
RUN_ENV_RESERVED, RUN_ENV_RESERVED_PREFIXES = ("PATH", "HOME", "TMPDIR", "LANG", "NODE_OPTIONS"), ("DYLD_", "LD_")


class LockInvalid(Exception):
    pass


def need(ok: bool, field: str) -> None:
    if not ok:
        raise LockInvalid(field)


def u64(v: Any) -> bool:
    return isinstance(v, int) and not isinstance(v, bool) and 0 <= v < 2**64


def strs(v: Any) -> bool:
    return isinstance(v, list) and all(isinstance(s, str) for s in v)


def shape(obj: Any, path: str, required: dict[str, Callable[[Any], bool]], optional: dict[str, Callable[[Any], bool]]) -> None:
    """serde deny_unknown_fields + field types. null is refused everywhere (stricter than lock.rs's Option fields)."""
    need(isinstance(obj, dict), path)
    need(not set(obj) - set(required) - set(optional), f"{path}: unknown field {sorted(set(obj) - set(required) - set(optional))}")
    for key, check in [*required.items(), *optional.items()]:
        need(key in obj or key not in required, f"{path}.{key} missing")
        try:
            need(key not in obj or check(obj[key]), f"{path}.{key}")
        except LockInvalid as exc:
            raise LockInvalid(f"{path}.{key}: {exc}") from None


def lower_hex(s: Any, n: int) -> bool:
    return isinstance(s, str) and re.fullmatch(f"[0-9a-f]{{{n}}}", s) is not None


def ctrl(c: str) -> bool:  # Rust char::is_control
    return ord(c) < 32 or 127 <= ord(c) < 160


def clean_relative(p: str) -> bool:  # integrity::clean_path(name, false)
    return bool(p) and not p.startswith("/") and not re.match(r"[A-Za-z]:", p) and "\\" not in p \
        and not any(map(ctrl, p)) and all(s not in ("", ".", "..") for s in p.split("/"))


def lock_id(s: str, lo: int, hi: int) -> bool:
    return lo <= len(s) <= hi and re.fullmatch(r"[a-z0-9][a-z0-9-]*", s) is not None


def https_url(v: str) -> bool:
    if any(c.isspace() or ctrl(c) or c == "\\" for c in v):
        return False
    try:
        u = urlsplit(v)
        u.port  # noqa: B018  (raises on a non-numeric or out-of-range port, like url::Url::parse)
        return u.scheme == "https" and bool(u.hostname) and u.username is None and u.password is None and "#" not in v
    except ValueError:
        return False


def http_path(p: str) -> bool:
    return p.startswith("/") and not any(c.isspace() or ctrl(c) for c in p)


def semver(v: str) -> tuple[int, int, int] | None:
    """semver::Version without pre-release/build; each part must fit u64."""
    m = re.fullmatch(SEMVER, v)
    parts = tuple(int(g) for g in m.groups()) if m else ()
    return parts if parts and all(p < 2**64 for p in parts) else None  # type: ignore[return-value]


def contract_version(v: str) -> tuple[int, int] | None:
    parts = semver(v if v.count(".") != 1 else v + ".0")
    return parts[:2] if parts else None


def run_env_ok(env: dict) -> bool:  # lock.rs check_run_env (J-19)
    if len(env) > 32 or sum(len(k.encode()) + len(v.encode()) for k, v in env.items()) > 8192:
        return False
    return all(re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", k) and k.upper() not in RUN_ENV_RESERVED
               and not k.upper().startswith(RUN_ENV_RESERVED_PREFIXES) and "\0" not in v
               and run_arg_ok(v) and "{content_files}" not in v for k, v in env.items())


def run_arg_ok(arg: str) -> bool:
    if any(v not in RUN_VARS for v in re.findall(r"\{[^}]*\}", arg)):
        return False
    return "{content_files}" not in arg or arg == "{content_files}"


def obj(required: dict, optional: dict | None = None) -> Callable[[Any], bool]:
    def check(v: Any) -> bool:
        shape(v, "object", required, optional or {})
        return True
    return check


def each(check: Callable[[Any], bool]) -> Callable[[Any], bool]:
    return lambda v: isinstance(v, list) and all(check(x) for x in v)


S, B = (lambda v: isinstance(v, str)), (lambda v: isinstance(v, bool))
LOCALIZED = obj({"zh": S, "en": S, "th": S})
ASSET = obj({"name": S, "sha256": S, "files": strs, "executables": strs}, {"url": S, "bytes": u64})
TOP_REQUIRED = {"schema": u64, "id": S, "version": S, "source": obj({"repo": S, "commit": S}),
                "assets": lambda v: isinstance(v, dict) and all(ASSET(a) for a in v.values()),
                "provides": each(obj({"id": S}, {"name": LOCALIZED, "summary": LOCALIZED, "tools": strs})),
                "requires": obj({}, {"kernel": strs, "operations": strs})}
TOP_OPTIONAL = {"contract": obj({"name": S, "major": u64, "min_minor": u64, "tested": S}), "release_url_base": S,
                "signing": obj({}, {"macos_team_id": S, "notarized": B, "unsigned": S}),
                "reproducible": obj({"toolchain": S, "recipe": S, "unsigned_sha256": lambda v: isinstance(v, dict) and all(isinstance(x, str) for x in v.values())}),
                "stop_grace_ms": u64, "health_failures_before_degraded": lambda v: u64(v) and v < 2**32,
                "assurance": each(obj({"id": S, "source": S})),
                "run": obj({"form": lambda v: v == "resident", "ready_http_path": S},
                           {"args": strs, "secret": lambda v: v == "stdin", "env": lambda v: isinstance(v, dict) and all(isinstance(x, str) for x in v.values())}),
                "content": each(obj({"id": S, "file": S, "url": S, "bytes": u64, "sha256": S, "default": B, "name": LOCALIZED, "summary": LOCALIZED}, {"lang": S})),
                "content_dir": S, "ui": obj({"path": S}), "start": lambda v: v in ("on_demand", "background")}


def validate(lock: Any) -> None:
    need(isinstance(lock, dict) and lock.get("schema") == 2, "schema")
    try:
        shape(lock, "lock", TOP_REQUIRED, TOP_OPTIONAL)
    except LockInvalid as exc:
        raise LockInvalid(f"shape: {exc}") from None
    need(lock_id(lock["id"], 1, 32), "id")
    need(lock["version"].startswith("v") and semver(lock["version"][1:]) is not None, "version (plain vX.Y.Z, no pre-release)")
    need(lower_hex(lock["source"]["commit"], 40), "source.commit")
    need(lock["source"]["repo"].startswith("https://github.com/"), "source.repo")
    contract = lock.get("contract")
    if contract:
        need(contract["name"] != "", "contract.name")
        tested = contract_version(contract["tested"])
        need(tested is not None and tested[0] == contract["major"] and tested[1] >= contract["min_minor"], "contract.tested")
    signing = lock.get("signing") or {}
    unsigned = signing.get("unsigned") is not None
    need(bool(lock["assets"]), "assets")
    macos = False
    for platform, asset in lock["assets"].items():
        os_, _, arch = platform.partition("-")
        need(os_ in ("darwin", "linux") and arch in ("arm64", "x64"), "assets.platform")
        macos |= os_ == "darwin"
        need(clean_relative(asset["name"]) and "/" not in asset["name"], "assets.name")
        need(lower_hex(asset["sha256"], 64), "assets.sha256")
        if asset.get("url") is not None:
            need(https_url(asset["url"]), "assets.url")
        else:
            need(lock.get("release_url_base") is not None and contract is not None, "release_url_base/contract")
        if asset.get("bytes") is not None:
            need(0 < asset["bytes"] <= MAX_ARCHIVE_BYTES, "assets.bytes")
        else:
            need(asset.get("url") is None and not unsigned, "assets.bytes")
        need(bool(asset["files"]) and len(set(asset["files"])) == len(asset["files"]) and all(map(clean_relative, asset["files"])), "assets.files")
        exes = asset["executables"]
        need(bool(exes) and len(set(exes)) == len(exes) and set(exes) <= set(asset["files"]), "assets.executables")
    if unsigned:
        need(signing["unsigned"].strip() != "" and not signing.get("macos_team_id") and not signing.get("notarized"), "signing.unsigned")
    elif lock.get("signing") is not None:
        need(re.fullmatch(r"[A-Z0-9]{10}", signing.get("macos_team_id", "")) is not None, "signing.macos_team_id")
    else:
        need(not macos, "signing")
    if lock.get("reproducible"):
        r = lock["reproducible"]
        need(r["toolchain"] != "" and r["recipe"] != "", "reproducible")
        need(all(k in lock["assets"] and lower_hex(v, 64) for k, v in r["unsigned_sha256"].items()), "reproducible.unsigned_sha256")
    if lock.get("release_url_base") is not None:
        raw, repo = lock["release_url_base"], lock["source"]["repo"][len("https://github.com"):].rstrip("/")
        u = urlsplit(raw)
        expected = f"{repo}/releases/download"
        need(u.scheme == "https" and raw.split("/")[2:3] == ["github.com"] and (u.path == expected or u.path.startswith(expected + "/"))
             and not any(seg in (".", "..") for seg in u.path.lower().replace("%2e", ".").split("/"))  # Url normalizes these away
             and "?" not in raw and "#" not in raw and not any(c.isspace() or c == "\\" for c in raw), "release_url_base")
    if lock.get("run"):
        need(http_path(lock["run"]["ready_http_path"]), "run.ready_http_path")
        need(all(map(run_arg_ok, lock["run"].get("args", []))), "run.args")
        need(run_env_ok(lock["run"].get("env", {})), "run.env (reserved name, bad template or over 32 entries / 8192 bytes)")
    if lock.get("content_dir") is not None:
        need(clean_relative(lock["content_dir"]) and "/" not in lock["content_dir"], "content_dir")
    if lock.get("ui"):
        need(http_path(lock["ui"]["path"]), "ui.path")
    content = lock.get("content", [])
    for key, ok in (("id", lambda v: lock_id(v, 1, 32)), ("file", lambda v: clean_relative(v) and "/" not in v)):
        values = [c[key] for c in content]
        need(len(set(values)) == len(values) and all(map(ok, values)), f"content.{key}")
    for c in content:
        need(https_url(c["url"]) and c["bytes"] > 0 and lower_hex(c["sha256"], 64), "content")
    ids = [p["id"] for p in lock["provides"]]
    need(len(set(ids)) == len(ids) and all(lock_id(i, 2, 32) for i in ids), "provides.id")


def no_duplicates(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """serde refuses a repeated field; json.load would keep the last one."""
    keys = [k for k, _ in pairs]
    need(len(set(keys)) == len(keys), f"duplicate field in {sorted(set(k for k in keys if keys.count(k) > 1))}")
    return dict(pairs)


def main(argv: list[str]) -> int:
    if len(argv) != 1:
        print("usage: check_component_lock.py <lock.json>", file=sys.stderr)
        return 2
    try:
        with open(argv[0], encoding="utf-8") as f:
            validate(json.load(f, object_pairs_hook=no_duplicates))
    except (OSError, json.JSONDecodeError, LockInvalid) as exc:
        print(f"invalid component lock: {exc}", file=sys.stderr)
        return 1
    print("component lock OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
