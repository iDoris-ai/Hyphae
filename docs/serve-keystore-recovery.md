# Recovering identities created through `hyphae serve` (macOS)

On first start, `hyphae serve --data-dir <dir>` creates an encrypted
`<dir>/keystore.json`. The password is a 43-character base64url text (32 random
bytes) that serve generates and stores **only** in your login keychain; nobody
is ever shown it. If that keychain item is lost (keychain reset, new Mac without keychain migration), the
identities in this keystore cannot be opened any more.

Make a backup as soon as an identity exists, and again after creating new ones.

## Where the password is

| Keychain field | Value |
|---|---|
| Service | `ai.idoris.hyphae` |
| Account | hex SHA-256 of the data directory's absolute path, symlinks resolved |
| Data | base64url (no padding) of the keystore password |

Each data directory has its own item. Serve never deletes items.

## 1. Read the keystore password

```bash
DATA_DIR="/path/to/your/data-dir"   # the --data-dir serve runs with
REAL=$(cd "$DATA_DIR" && pwd -P) || echo "no such data dir: $DATA_DIR"
ACCOUNT=$(printf %s "$REAL" | shasum -a 256 | cut -d' ' -f1)
PW=$(security find-generic-password -s ai.idoris.hyphae -a "$ACCOUNT" -w \
  | tr '_-' '/+' \
  | awk '{n=length($0)%4; if(n==2)$0=$0"=="; if(n==3)$0=$0"="; print}' \
  | base64 -D)
[ -n "$PW" ] || echo "no password read: check DATA_DIR (security exit 44 = no keychain item)"
```

macOS may ask you to allow `security` to read the item; choose **Allow**.
`PW` now holds the keystore password. It is kept in a shell variable and
never passed as a command-line argument.

## 2. Export a backup

Recommended: an encrypted NIP-49 backup (`ncryptsec`) protected by a
passphrase you choose and remember. Type the passphrase with `read -rs` so it
stays out of your shell history. The first stdin line is the keystore
password, the second is your backup passphrase:

```bash
printf 'backup passphrase: '; read -rs BP; echo
printf '%s\n%s\n' "$PW" "$BP" \
  | hyphae --data-dir "$DATA_DIR" identity export --nickname alice \
      --password-stdin --format ncryptsec --out alice.ncryptsec
```

Or the plaintext secret key (handle it like a password):

```bash
printf '%s\n' "$PW" \
  | hyphae --data-dir "$DATA_DIR" identity export --nickname alice \
      --password-stdin --out alice.nsec
```

`--out` writes a new file with mode 0600. Export only reads the keystore, so
it works while serve is running. Repeat for each nickname (`hyphae --data-dir
"$DATA_DIR" identity list` shows them). Keep `BP` set if you restore next;
otherwise finish with `unset PW BP`.

## 3. Restore

Restore into an **encrypted** serve keystore. Do not import into an empty
directory first: with no keystore file, `identity import` writes the key
unencrypted, and serve then keeps using that unencrypted keystore.

1. Start serve once with the new data directory, then stop it. On first start
   it creates the encrypted `keystore.json` and that directory's keychain item.
2. Run step 1 above with `DATA_DIR` set to the new directory, to get its `PW`.
3. Import each backup. The stdin order is keystore password, backup
   passphrase, then the key:

```bash
printf '%s\n%s\n%s\n' "$PW" "$BP" "$(cat alice.ncryptsec)" \
  | hyphae --data-dir "$DATA_DIR" identity import -n alice \
      --password-stdin --ncryptsec-stdin
```

   For a plaintext backup use `--nsec-stdin` and leave out the passphrase line:
   `printf '%s\n%s\n' "$PW" "$(cat alice.nsec)" | hyphae --data-dir "$DATA_DIR" identity import -n alice --password-stdin --nsec-stdin`.
4. `unset PW BP`, then start serve again.
