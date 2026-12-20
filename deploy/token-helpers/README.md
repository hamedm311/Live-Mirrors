# Origin-auth token helpers

Some origins (CloudLinux / TuxCare: `repo.alt.tuxcare.com`, `repo.cloudlinux.com`)
serve files only when a short-lived token sits in the request path:

    https://repo.alt.tuxcare.com/alt-php-els/<TOKEN>/rpm/el/10/.../x.rpm

LiveMirror can mirror such a repository: enable **origin authentication** on the
mirror (panel → the mirror → «احراز هویت مبدأ»), set the path prefix
(`/alt-php-els`) and the license key, and pick a *token helper* from this
directory. LiveMirror strips the client's token, inserts its own current token
when it fetches from the origin, and caches the file under the token-free path.

## The helper contract

A token helper is a program in this directory (root-owned; a panel admin can
pick one but cannot add one). LiveMirror runs it to obtain a current token.

- **stdout**: the current token (a JWT, `header.payload.signature`), nothing else
  on the last line. Exit status 0.
- **exit non-zero**: refresh failed; LiveMirror keeps using the cached token
  until it expires and retries with back-off.
- **the license key** is passed in the environment as `LIVEMIRROR_TOKEN_SECRET`,
  and also written to `license.key` in the working directory. It is **never** a
  command-line argument and is never logged.
- **working directory** (`$PWD`, also `$LIVEMIRROR_STATE_DIR`) is private to the
  mirror and writable; keep registration state (a `systemid` cache) there, not
  next to the script, which is read-only.
- LiveMirror reads the token's `exp` claim and refreshes shortly before it
  expires, so the helper may simply return a cached token until it is near exp.

Environment the helper receives: `LIVEMIRROR_TOKEN_SECRET`, `LIVEMIRROR_MIRROR`,
`LIVEMIRROR_STATE_DIR`, `HOME` (= the working dir), `PATH`.

## CloudLinux / TuxCare

Use a Python CLN client that registers once from the license key and then
returns JWTs (the official protocol is `python3-rhn-setup`'s `rhnreg.py`). Adapt
it to this contract:

1. read the key from `os.environ["LIVEMIRROR_TOKEN_SECRET"]` (or `./license.key`);
2. keep the registration cache (systemid) in the **current working directory**,
   not beside the script;
3. print **only** the token to stdout.

Then place it here (e.g. `cln-token.py`), `chmod +x`, and set the mirror's helper
command to its absolute path.

## file-token.sh

`file-token.sh` prints the token from `token.jwt` in the working directory. Use
it when another process (a cron job, your own script) writes the current token
there, or to test the feature with a token you paste in yourself.
