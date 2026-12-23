#!/usr/bin/env python3
"""Boot a test image in QEMU and run commands on its serial console.

    distro/test/vm.py IMAGE LOG [options] [< script]

Boots IMAGE (made by distro/mkimage.sh -c) on a copy-on-write overlay,
signs in as root, runs each line of the script and prints each
command's output and exit status.  Everything the console prints goes
to LOG.  Needs QEMU, and the OVMF (amd64) or AAVMF (arm64) firmware.

Options:
  --arm64        boot an arm64 image (default: amd64)
  --bios         boot an amd64 image from BIOS rather than UEFI
  --check        stop at the first step that fails, and exit 1
  --script FILE  read the script from FILE rather than standard input
  --keep         run on IMAGE itself rather than on an overlay
  --work DIR     where the overlay and other run files go
                 (default: LOG's directory)
  --display WxH  give the VM a screen of W by H pixels, a USB keyboard
                 and tablet, for the @screenshot, @click and @key steps
  --memory MB    the VM's memory (default: 4096)

Script lines:
  COMMAND             run a shell command as the signed-in user
  [exit=N] COMMAND    the command should exit with N (or "any");
                      otherwise it should exit with 0
  [timeout=S] ...     wait up to S seconds (default 600); the two can
                      be combined: [exit=2 timeout=60] COMMAND
  @login USER [PW]    sign out, and sign in at the console as USER
  @signin USER [PW]   sign in at the login prompt the console shows
  @logout             sign out, and leave the console to what follows
  @expect REGEX       wait for the console to show REGEX ([timeout=S])
  @send TEXT          type TEXT and Return; @send alone, just Return.
                      {1} is what the first group matched, in the last
                      @expect that had one
  @passwd OLD|NEW     change the password with passwd(1)
  @reboot             restart, and sign in as root again
  @match REGEX        the last step's output should match REGEX
  @nomatch REGEX      ... and should not
  @sleep SECS         wait, reading the console
  @screenshot FILE    save the screen as a PNG (with --display)
  @click X Y [BTN]    click at X,Y on the screen (left, right or middle)
  @key KEYS           press keys together, as QEMU names them: ctrl-alt-t
  # text              a comment, printed as a heading

The images have no root password; they are for testing.  Under GitHub
Actions, a failure is also reported as an annotation on the script line.
"""
import json, os, platform, re, shutil, socket, subprocess, sys, time

argv = sys.argv[1:]


def take(name, default=None):
    """Take --name VALUE (or --name=VALUE) out of argv."""
    for i, a in enumerate(argv):
        if a == name and i + 1 < len(argv):
            value = argv[i + 1]
            del argv[i:i + 2]
            return value
        if a.startswith(name + "="):
            del argv[i]
            return a.split("=", 1)[1]
    return default


def flag(name):
    if name in argv:
        argv.remove(name)
        return True
    return False


arm64 = flag("--arm64")
bios = flag("--bios")
check = flag("--check")
keep = flag("--keep")
flag("--nodefaults")    # always on now; accepted for old scripts
script_path = take("--script")
work = take("--work")
display = take("--display")
memory = take("--memory", "4096")
if len(argv) != 2 or any(a.startswith("--") for a in argv):
    sys.exit(__doc__.strip())
image, log = argv
work = os.path.abspath(work or os.path.dirname(os.path.abspath(log)))
os.makedirs(work, exist_ok=True)

# Each run gets its own files, named after its log, so runs can overlap.
tag = os.path.splitext(os.path.basename(log))[0]
sock = os.path.join(work, f"serial-{tag}.sock")
qmp_sock = os.path.join(work, f"qmp-{tag}.sock")

# An image can be a qcow2 overlay left by an earlier run, to carry on from it.
base_fmt = "qcow2" if image.endswith(".qcow2") else "raw"
disk, fmt = image, base_fmt
if not keep:
    # A copy-on-write overlay: the image stays as it is, and the run's
    # writes take only the space they need.
    disk, fmt = os.path.join(work, f"run-{tag}.qcow2"), "qcow2"
    if os.path.exists(disk):
        os.unlink(disk)
    subprocess.run(["qemu-img", "create", "-q", "-f", "qcow2", "-F", base_fmt,
                    "-b", os.path.abspath(image), disk], check=True)

# Use KVM when the host can run the guest's architecture with it, as
# GitHub's Linux runners can for amd64 once /dev/kvm is opened up.
host = platform.machine().lower()
native = (arm64 and host in ("aarch64", "arm64")) or \
    (not arm64 and host in ("x86_64", "amd64"))
kvm = native and os.access("/dev/kvm", os.R_OK | os.W_OK)
accel = ["-accel", "kvm", "-cpu", "host"] if kvm else ["-accel", "tcg"]

# -nodefaults leaves out QEMU's default devices, among them an empty IDE
# CD-ROM whose probe can stall the root mount after a warm reset.
common = ["-nodefaults", "-m", memory, "-smp", "4",
          "-display", "none", "-monitor", "none",
          "-serial", f"unix:{sock},server=on,wait=on"]
if display:
    # A screen the firmware and the loader can use, at the size asked
    # for, and absolute pointing so that a click lands where it's aimed.
    width, height = (int(n) for n in display.lower().split("x"))
    screen = "virtio-gpu-pci" if arm64 else "VGA"
    common += ["-device", f"{screen},xres={width},yres={height}",
               "-device", "qemu-xhci", "-device", "usb-kbd",
               "-device", "usb-tablet",
               "-qmp", f"unix:{qmp_sock},server=on,wait=off"]
if arm64:
    code = os.environ.get("AAVMF_CODE", "/usr/share/AAVMF/AAVMF_CODE.fd")
    vars_in = os.environ.get("AAVMF_VARS", "/usr/share/AAVMF/AAVMF_VARS.fd")
    vars_copy = os.path.join(work, f"AAVMF_VARS-{tag}.fd")
    shutil.copyfile(vars_in, vars_copy)
    if not kvm:
        accel += ["-cpu", "cortex-a72"]
    args = ["qemu-system-aarch64", "-M", "virt"] + accel + common + [
            "-drive", f"if=pflash,format=raw,readonly=on,file={code}",
            "-drive", f"if=pflash,format=raw,file={vars_copy}",
            "-drive", f"file={disk},format={fmt},if=none,id=d0",
            "-device", "virtio-blk-pci,drive=d0",
            "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0"]
else:
    args = ["qemu-system-x86_64"] + accel + common + [
            "-drive", f"file={disk},format={fmt},if=virtio",
            "-netdev", "user,id=n0", "-device", "e1000,netdev=n0"]
    if not bios:
        code = os.environ.get("OVMF_CODE", "/usr/share/OVMF/OVMF_CODE_4M.fd")
        vars_in = os.environ.get("OVMF_VARS", "/usr/share/OVMF/OVMF_VARS_4M.fd")
        vars_copy = os.path.join(work, f"OVMF_VARS-{tag}.fd")
        shutil.copyfile(vars_in, vars_copy)
        args += ["-drive", f"if=pflash,format=raw,readonly=on,file={code}",
                 "-drive", f"if=pflash,format=raw,file={vars_copy}"]


def start():
    """Start QEMU on the disk and connect to its serial console."""
    global qemu, s, qmp
    qmp = None
    for old in (sock, qmp_sock):
        if os.path.exists(old):
            os.unlink(old)
    qemu = subprocess.Popen(args)
    for _ in range(100):
        if os.path.exists(sock):
            break
        time.sleep(0.1)
    s = socket.socket(socket.AF_UNIX)
    s.connect(sock)
    s.settimeout(1)


class Failed(Exception):
    pass


def monitor(command, **arguments):
    """Run a QMP command, connecting to QEMU's monitor the first time."""
    global qmp
    if not display:
        raise Failed("screen steps need --display")
    if qmp is None:
        conn = socket.socket(socket.AF_UNIX)
        conn.connect(qmp_sock)
        qmp = conn.makefile("rw")
        json.loads(qmp.readline())          # the greeting
        monitor("qmp_capabilities")
    qmp.write(json.dumps({"execute": command, "arguments": arguments}) + "\n")
    qmp.flush()
    while True:
        reply = json.loads(qmp.readline())
        if "error" in reply:
            raise Failed(f"QEMU refused {command}: {reply['error'].get('desc')}")
        if "return" in reply:                # anything else is an event
            return reply["return"]


def annotate(lineno, message):
    """Report a failure as a GitHub Actions annotation on the script line."""
    if os.environ.get("GITHUB_ACTIONS") != "true":
        return
    where = ""
    if script_path:
        path = os.path.relpath(os.path.abspath(script_path),
                               os.environ.get("GITHUB_WORKSPACE", os.getcwd()))
        where = f"file={path},line={lineno},"
    text = message.replace("%", "%25").replace("\r", "").replace("\n", "%0A")
    title = "Test on the " + ("arm64" if arm64 else "amd64") + " image failed"
    print(f"::error {where}title={title}::{text}", flush=True)


print(f"[booting {os.path.basename(image)} with "
      f"{'KVM' if kvm else 'emulation'}]", flush=True)
start()
logf = open(log, "wb")
buf = b""


def expect(pattern, timeout):
    """Read until pattern matches; return the text before the match."""
    global buf
    rx = re.compile(pattern.encode())
    end = time.time() + timeout
    while True:
        m = rx.search(buf)
        if m:
            before = buf[:m.start()]
            groups = [g.decode() for g in m.groups()]
            buf = buf[m.end():]
            return (before.decode(errors="replace"), groups) if groups \
                else before.decode(errors="replace")
        if time.time() > end:
            raise TimeoutError(f"waiting {timeout}s for {pattern!r}; the console "
                               "last showed:\n" + buf[-2000:].decode(errors="replace"))
        if qemu.poll() is not None:
            raise RuntimeError("QEMU exited")
        try:
            data = s.recv(65536)
        except socket.timeout:
            continue
        logf.write(data)
        logf.flush()
        buf += data


def send(text):
    s.sendall(text.encode())


def login(user="root", password=None):
    send(user + "\r")
    if password is not None:
        expect(r"Password:", 60)
        send(password + "\r")
    # Encrypting a home folder at sign-in happens here.  Once it has
    # shown a recovery key, it asks for the key's last two groups.
    shown = ""
    while True:
        before, (what,) = expect(
            r"(# |\$ |% |type its last two groups: )", 900)
        shown += before
        if what.startswith("type its"):
            keys = re.findall(r"recovery key: (\S+)", shown)
            end = keys[-1][-9:] if keys else ""
            shown += what + end + "\n"
            send(end + "\r")
            continue
        break
    send("export PS1='@@PROM''PT@@ ' PAGER=cat TERM=dumb\r")
    expect(r"@@PROMPT@@ ", 60)
    return shown


script = open(script_path) if script_path else sys.stdin
started = began = time.time()
failed = None
steps = 0
lineno = 0
try:
    expect(r"login: ", 1800)
    print(f"[login prompt after {time.time() - started:.0f}s]", flush=True)
    login()
    last = ""           # the last step's output, for @match
    expected = []       # what the last @expect's groups matched, for @send
    for lineno, line in enumerate(script, 1):
        cmd = line.rstrip("\n")
        if not cmd.strip():
            continue
        if cmd.startswith("#"):
            print(cmd, flush=True)
            continue
        opts = {}
        m = re.match(r"^\[([a-z]+=\S+(?: [a-z]+=\S+)*)\] (.*)", cmd)
        if m:
            opts = dict(kv.split("=", 1) for kv in m.group(1).split())
            cmd = m.group(2)
        want = opts.get("exit", "0")
        timeout = int(opts.get("timeout", 600))

        def check_exit(code, what):
            if check and want != "any" and code != want:
                raise Failed(f"{what} exited with {code}, not {want}:\n{last}")

        if cmd.startswith(("@match ", "@nomatch ")):
            directive, _, pattern = cmd.partition(" ")
            found = re.search(pattern, last, re.M) is not None
            if found != (directive == "@match"):
                print(f"[{'no match' if not found else 'unexpected match'} "
                      f"for {pattern!r}]", flush=True)
                if check:
                    raise Failed(f"{directive} {pattern!r} failed; the output "
                                 f"was:\n{last}")
            continue
        steps += 1
        if cmd.startswith("@sleep "):
            try:
                expect(r"(?!)", float(cmd.split()[1]))
            except TimeoutError:
                pass
            continue
        if cmd.startswith("@screenshot "):
            path = os.path.abspath(cmd.split(None, 1)[1])
            os.makedirs(os.path.dirname(path), exist_ok=True)
            monitor("screendump", filename=path, format="png")
            print(f"[screenshot: {path}]", flush=True)
            continue
        if cmd.startswith("@click "):
            x, y, *button = cmd.split()[1:]
            monitor("input-send-event", events=[
                {"type": "abs", "data": {"axis": "x", "value": int(x) * 32767 // (width - 1)}},
                {"type": "abs", "data": {"axis": "y", "value": int(y) * 32767 // (height - 1)}}])
            for down in (True, False):
                time.sleep(0.1)
                monitor("input-send-event", events=[{"type": "btn", "data": {
                    "down": down, "button": button[0] if button else "left"}}])
            continue
        if cmd.startswith("@key "):
            monitor("send-key", keys=[{"type": "qcode", "data": k}
                                      for k in cmd.split()[1].split("-")])
            continue
        if cmd == "@logout":
            send("exit\r")
            last = ""
            continue
        if cmd.startswith("@expect "):
            pattern = cmd[len("@expect "):]
            before, (seen, *groups) = expect("(" + pattern + ")", timeout)
            expected = groups or expected
            shown = (before + seen).replace("\r", "")
            for l in shown.split("\n"):
                print("  | " + l)
            print(flush=True)
            last = shown
            continue
        if cmd == "@send" or cmd.startswith("@send "):
            send(re.sub(r"\{(\d)\}", lambda m: expected[int(m.group(1)) - 1],
                        cmd[len("@send "):]) + "\r")
            continue
        if cmd.startswith(("@login ", "@signin ")):
            # Sign in at the console, signing out first for @login, so
            # PAM runs as it would for a person.
            directive, _, rest = cmd.partition(" ")
            user, _, password = rest.partition(" ")
            if directive == "@login":
                send("exit\r")
            expect(r"login: ", 120 if directive == "@login" else timeout)
            shown = login(user, password or None)
            print(f"[signed in as {user}]", flush=True)
            # What signing in printed, less the message of the day.
            kept = [l for l in shown.replace("\r", "").split("\n")
                    if l.strip() and "resizewin" not in l]
            for l in kept:
                print("  | " + l)
            print(flush=True)
            last = "\n".join(kept)
            continue
        if cmd.startswith("@passwd "):
            # Answer passwd(1)'s prompts: "@passwd OLD|NEW".
            old, _, new = cmd[len("@passwd "):].partition("|")
            send("passwd; echo \"@@EXIT@@$?@@\"\r")
            expect(r"Old Password:", 60)
            send(old + "\r")
            # pam_ut_home can refuse before the new password is asked for.
            out, (what,) = expect(r"(New Password:|@@EXIT@@\d+@@)", 120)
            if what.startswith("New"):
                send(new + "\r")
                expect(r"Retype New Password:", 60)
                send(new + "\r")
                out, (code,) = expect(r"@@EXIT@@(\d+)@@", 120)
            else:
                code = re.search(r"\d+", what).group()
            expect(r"@@PROMPT@@ ", 30)
            last = out.replace("\r", "").strip()
            print("$ passwd")
            print(last)
            if code != "0":
                print(f"[exit {code}]")
            print(flush=True)
            check_exit(code, "passwd")
            continue
        if cmd == "@reboot":
            started = time.time()
            send("shutdown -r now\r")
            try:
                expect(r"login: ", 420)
                print(f"[rebooted; login prompt after {time.time() - started:.0f}s]\n",
                      flush=True)
            except TimeoutError:
                # Under emulation a warm restart sometimes stops after the
                # kernel mounts the root file system.  Start the VM again
                # on the same disk, as after a power cut.
                qemu.kill()
                qemu.wait()
                s.close()
                buf = b""
                start()
                expect(r"login: ", 1800)
                print("[the restart hung; started the VM again, login prompt "
                      f"after {time.time() - started:.0f}s]\n", flush=True)
            login()
            last = ""
            continue
        send(cmd + "; echo \"@@EXIT@@$?@@\"\r")
        out, (code,) = expect(r"@@EXIT@@(\d+)@@", timeout)
        expect(r"@@PROMPT@@ ", 30)
        # Drop the echoed command line, which ends with the marker.  It
        # can come twice, when the line arrives before the shell's line
        # editor has the terminal: once from the terminal, then from the
        # editor.  A long line can wrap, so drop everything up to the
        # last echo.
        lines = out.replace("\r", "").split("\n")
        echoed = [i for i, l in enumerate(lines[:12])
                  if 'echo "@@EXIT@@$?@@"' in l]
        if echoed:
            lines = lines[echoed[-1] + 1:]
        elif lines and cmd[:20] in lines[0]:
            lines = lines[1:]
        last = "\n".join(lines).rstrip()
        print(f"$ {cmd}")
        print(last)
        if code != "0":
            print(f"[exit {code}]")
        print(flush=True)
        check_exit(code, f"'{cmd}'")
    send("shutdown -p now\r")
    # Keep reading the console, or the guest stalls on a full buffer.
    try:
        expect(r"(?!)", 300)
    except (RuntimeError, TimeoutError, OSError):
        pass
except Failed as e:
    failed = (lineno, str(e))
except (TimeoutError, RuntimeError, OSError) as e:
    failed = (lineno, f"{type(e).__name__}: {e}")
finally:
    if qemu.poll() is None:
        qemu.kill()
    logf.close()

if failed:
    lineno, message = failed
    where = f" at line {lineno}" if lineno else " while booting"
    print(f"FAILED{where}: {message}", flush=True)
    annotate(lineno, message)
    sys.exit(1)
print(f"[{steps} steps passed in {time.time() - began:.0f}s]" if check
      else f"[{steps} steps run]", flush=True)
