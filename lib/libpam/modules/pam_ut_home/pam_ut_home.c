/*-
 * SPDX-License-Identifier: BSD-2-Clause
 *
 * Redistribution and use in source and binary forms, with or without
 * modification, are permitted provided that the following conditions
 * are met:
 * 1. Redistributions of source code must retain the above copyright
 *    notice, this list of conditions and the following disclaimer.
 * 2. Redistributions in binary form must reproduce the above copyright
 *    notice, this list of conditions and the following disclaimer in the
 *    documentation and/or other materials provided with the distribution.
 *
 * THIS SOFTWARE IS PROVIDED BY THE AUTHOR AND CONTRIBUTORS ``AS IS'' AND
 * ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
 * IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
 * ARE DISCLAIMED.  IN NO EVENT SHALL THE AUTHOR OR CONTRIBUTORS BE LIABLE
 * FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
 * DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS
 * OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION)
 * HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT
 * LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY
 * OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF
 * SUCH DAMAGE.
 */

/*
 * Opens a person's encrypted home folder with their password, and
 * encrypts it as they sign in when they asked for that.
 *
 * An encrypted home folder has a random key of its own, kept in a key
 * file named after the account in /home/.keys, locked with the person's
 * password and with a recovery key.  At authentication, this module has
 * the helper open the key with the password, and puts the key in the
 * password's place for pam_zfs_key, after it, which unlocks the home
 * folder with it.  When the password changes, the helper locks the key
 * with the new one.
 *
 * "ut encryption on NAME --at-sign-in" asks for a home folder to be
 * encrypted at its owner's next sign-in, as a file named after the
 * account in /var/db/utd/encrypt-at-sign-in.  OpenPAM forgets the
 * password once authentication is over, so for such a person the auth
 * step keeps a copy.  The session step hands it to the helper, which asks
 * the system services to encrypt the home folder and prints what the
 * person should see, recovery key included, and then opens the new key
 * for pam_zfs_key.
 *
 * sshd's keyboard-interactive authentication, its usual way of asking
 * for the password, runs the auth and account steps in a process of its
 * own, so the key never reaches pam_zfs_key in the session's.  With the
 * "unlock" option, the auth step keeps the key, and the account step, once
 * the account has been let in, has the helper unlock the home folder with
 * it; pam_zfs_key still counts the session, so that the home folder locks
 * when the last one ends.
 *
 * A sign-in whose authentication didn't open the key, such as one over
 * SSH with a key, leaves the home folder locked; the session step says so,
 * and how to unlock it.
 *
 * When a recovery key is shown at sign-in, the person types its end back,
 * to check they've written it down; the helper records that they did.  A
 * key that hasn't been checked is asked about at a later sign-in, as is
 * one that was checked long ago.
 *
 * Nothing here ever refuses a sign-in; it refuses a password change that
 * would leave the home folder opening with another password than the
 * account's.
 */

#include <sys/param.h>
#include <sys/mount.h>
#include <sys/stat.h>
#include <sys/wait.h>

#include <ctype.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <pwd.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define PAM_SM_AUTH
#define PAM_SM_ACCOUNT
#define PAM_SM_SESSION
#define PAM_SM_PASSWORD

#include <security/pam_appl.h>
#include <security/pam_modules.h>
#include <security/openpam.h>

#define DEFAULT_REQUESTS	"/var/db/utd/encrypt-at-sign-in"
#define DEFAULT_KEYS		"/home/.keys"
#define DEFAULT_HELPER		"/usr/local/libexec/ut-home"
#define PASSWORD_DATA		"pam_ut_home_password"
#define KEY_FAILED_DATA		"pam_ut_home_key_failed"
#define KEY_OPENED_DATA		"pam_ut_home_key_opened"
#define KEY_DATA		"pam_ut_home_key"

/* The helper's exit statuses. */
#define HELPER_OK		0	/* done */
#define HELPER_WRONG		1	/* the password doesn't open the key */
#define HELPER_SHOWN_KEY	10	/* sign-in: it showed a recovery key */

/* A key, in hexadecimal, as the helper prints it. */
#define KEY_CHARS		64

/*
 * How sign-in's helper shows a new recovery key, which the person then
 * types the last two groups of, to check they've written it down, as
 * ut(1) asks: up to three times, showing it again after a wrong answer.
 */
#define RECOVERY_LINE		"Your recovery key: "
#define RECOVERY_SIZE		64
#define TYPE_BACK_PROMPT	"To check you've written it down, type its " \
				"last two groups: "
#define TYPE_BACK_CHARS		8
#define TYPE_BACK_TRIES		3

/* The data KEY_FAILED_DATA and KEY_OPENED_DATA are set to. */
static int key_failed = 1;
static int key_opened = 1;

static void
free_password(pam_handle_t *pamh __unused, void *data, int status __unused)
{
	explicit_bzero(data, strlen(data));
	free(data);
}

static int
valid_user(const char *user)
{
	return (*user != '\0' && strchr(user, '/') == NULL &&
	    strcmp(user, ".") != 0 && strcmp(user, "..") != 0);
}

static const char *
option(pam_handle_t *pamh, const char *name, const char *dflt)
{
	const char *v;

	return ((v = openpam_get_option(pamh, name)) != NULL ? v : dflt);
}

/* Is there a file named after the account in the folder an option names? */
static int
has_file(pam_handle_t *pamh, const char *opt, const char *dflt,
    const char *user)
{
	char path[PATH_MAX];
	struct stat st;

	if (!valid_user(user) || snprintf(path, sizeof(path), "%s/%s",
	    option(pamh, opt, dflt), user) >= (int)sizeof(path))
		return (0);
	return (lstat(path, &st) == 0 && S_ISREG(st.st_mode));
}

/* Is a module data item set? */
static int
has_data(pam_handle_t *pamh, const char *name)
{
	const void *data;

	return (pam_get_data(pamh, name, &data) == PAM_SUCCESS &&
	    data != NULL);
}

/* Is the account's home folder a mount point, as it is once unlocked? */
static int
home_mounted(const char *user)
{
	char home[PATH_MAX];
	struct statfs sfs;
	struct passwd *pw;

	if ((pw = getpwnam(user)) == NULL || pw->pw_dir == NULL ||
	    realpath(pw->pw_dir, home) == NULL || statfs(home, &sfs) != 0)
		return (0);
	return (strcmp(sfs.f_mntonname, home) == 0);
}

/*
 * Run the helper with input on its standard input, and return its exit
 * status, or -1.  Unless out is given, each line it prints is shown to
 * the person as it prints it, and a recovery key among them is copied
 * to shown, if given; otherwise out gets what it prints.
 */
static int
run_helper(pam_handle_t *pamh, const char *mode, const char *user,
    const char *input, size_t inlen, char *out, size_t outsize,
    char *shown, size_t shownsize)
{
	struct sigaction ign, opipe;
	char line[PAM_MAX_MSG_SIZE], buf[512];
	char *env[3] = { NULL, NULL, NULL };
	const char *helper;
	size_t len;
	ssize_t n;
	pid_t pid;
	int in[2] = { -1, -1 }, outp[2] = { -1, -1 }, status, i, r, ret;

	ret = -1;
	helper = option(pamh, "helper", DEFAULT_HELPER);
	if (asprintf(&env[0], "PAM_USER=%s", user) < 0 ||
	    asprintf(&env[1], "UT_HOME_KEYS=%s",
	    option(pamh, "keys", DEFAULT_KEYS)) < 0) {
		openpam_log(PAM_LOG_ERROR, "asprintf(): %m");
		goto done;
	}
	if (pipe(in) != 0 || pipe(outp) != 0) {
		openpam_log(PAM_LOG_ERROR, "pipe(): %m");
		goto done;
	}
	/* A helper that exits early mustn't end the sign-in. */
	ign.sa_handler = SIG_IGN;
	ign.sa_flags = 0;
	(void)sigemptyset(&ign.sa_mask);
	(void)sigaction(SIGPIPE, &ign, &opipe);
	if ((pid = fork()) == -1) {
		openpam_log(PAM_LOG_ERROR, "fork(): %m");
		(void)sigaction(SIGPIPE, &opipe, NULL);
		goto done;
	}
	if (pid == 0) {
		(void)sigaction(SIGPIPE, &opipe, NULL);
		if (dup2(in[0], STDIN_FILENO) == -1 ||
		    dup2(outp[1], STDOUT_FILENO) == -1)
			_exit(127);
		i = open("/dev/null", O_WRONLY);
		if (i == -1 || dup2(i, STDERR_FILENO) == -1)
			_exit(127);
		closefrom(STDERR_FILENO + 1);
		execle(helper, helper, mode, (char *)NULL, env);
		_exit(127);
	}
	(void)close(in[0]);
	(void)close(outp[1]);
	in[0] = outp[1] = -1;

	/* Passwords are far smaller than a pipe holds, so this won't block. */
	(void)write(in[1], input, inlen);
	(void)close(in[1]);
	in[1] = -1;

	len = 0;
	for (;;) {
		n = read(outp[0], buf, sizeof(buf));
		if (n == -1 && errno == EINTR)
			continue;
		if (n <= 0)
			break;
		for (i = 0; i < n; i++) {
			if (out != NULL) {
				if (len < outsize - 1)
					out[len++] = buf[i];
				continue;
			}
			if (buf[i] == '\n' || len == sizeof(line) - 1) {
				line[len] = '\0';
				if (shown != NULL && strncmp(line,
				    RECOVERY_LINE, strlen(RECOVERY_LINE)) == 0)
					(void)strlcpy(shown, line +
					    strlen(RECOVERY_LINE), shownsize);
				(void)pam_info(pamh, "%s", line);
				len = 0;
				if (buf[i] == '\n')
					continue;
			}
			line[len++] = buf[i];
		}
	}
	explicit_bzero(buf, sizeof(buf));
	if (out != NULL)
		out[len] = '\0';
	else if (len > 0) {
		line[len] = '\0';
		(void)pam_info(pamh, "%s", line);
	}
	explicit_bzero(line, sizeof(line));
	while ((r = waitpid(pid, &status, 0)) == -1 && errno == EINTR)
		;
	(void)sigaction(SIGPIPE, &opipe, NULL);
	if (r != -1 && WIFEXITED(status))
		ret = WEXITSTATUS(status);
	if (ret != HELPER_OK && ret != HELPER_WRONG &&
	    ret != HELPER_SHOWN_KEY)
		openpam_log(PAM_LOG_ERROR, "%s %s failed for %s", helper, mode,
		    user);
done:
	for (i = 0; i < 2; i++) {
		if (in[i] != -1)
			(void)close(in[i]);
		if (outp[i] != -1)
			(void)close(outp[i]);
	}
	free(env[0]);
	free(env[1]);
	return (ret);
}

/*
 * Open a home folder's key with a password, into key, which holds
 * KEY_CHARS + 2.  Returns HELPER_OK, HELPER_WRONG, or -1.
 */
static int
open_key(pam_handle_t *pamh, const char *user, const char *password,
    char *key, size_t size)
{
	int r;

	r = run_helper(pamh, "key", user, password, strlen(password), key,
	    size, NULL, 0);
	if (r == HELPER_OK) {
		key[strcspn(key, "\n")] = '\0';
		if (strlen(key) == KEY_CHARS)
			return (HELPER_OK);
		openpam_log(PAM_LOG_ERROR, "the helper printed no key for %s",
		    user);
	}
	explicit_bzero(key, size);
	return (r == HELPER_WRONG ? HELPER_WRONG : -1);
}

PAM_EXTERN int
pam_sm_authenticate(pam_handle_t *pamh, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	char key[KEY_CHARS + 2];
	const void *password;
	const char *user;
	char *copy;

	/* Nothing is kept from an earlier attempt. */
	(void)pam_set_data(pamh, PASSWORD_DATA, NULL, NULL);
	(void)pam_set_data(pamh, KEY_FAILED_DATA, NULL, NULL);
	(void)pam_set_data(pamh, KEY_OPENED_DATA, NULL, NULL);
	(void)pam_set_data(pamh, KEY_DATA, NULL, NULL);
	if (pam_get_user(pamh, &user, NULL) != PAM_SUCCESS ||
	    !valid_user(user))
		return (PAM_IGNORE);
	if (pam_get_item(pamh, PAM_AUTHTOK, &password) != PAM_SUCCESS ||
	    password == NULL || *(const char *)password == '\0')
		return (PAM_IGNORE);

	if (openpam_get_option(pamh, "keys_only") == NULL &&
	    has_file(pamh, "requests", DEFAULT_REQUESTS, user) &&
	    (copy = strdup(password)) != NULL &&
	    pam_set_data(pamh, PASSWORD_DATA, copy, free_password) !=
	    PAM_SUCCESS)
		free_password(pamh, copy, 0);

	if (has_file(pamh, "keys", DEFAULT_KEYS, user)) {
		switch (open_key(pamh, user, password, key, sizeof(key))) {
		case HELPER_OK:
			/* For pam_zfs_key; OpenPAM forgets it after auth. */
			(void)pam_set_item(pamh, PAM_AUTHTOK, key);
			(void)pam_set_data(pamh, KEY_OPENED_DATA, &key_opened,
			    NULL);
			/* For the account step; see pam_sm_acct_mgmt(). */
			if (openpam_get_option(pamh, "unlock") != NULL &&
			    (copy = strdup(key)) != NULL &&
			    pam_set_data(pamh, KEY_DATA, copy, free_password) !=
			    PAM_SUCCESS)
				free_password(pamh, copy, 0);
			break;
		case HELPER_WRONG:
			/* Said in the session, if the password was right. */
			(void)pam_set_data(pamh, KEY_FAILED_DATA, &key_failed,
			    NULL);
			break;
		}
		explicit_bzero(key, sizeof(key));
	}
	return (PAM_IGNORE);
}

/*
 * A recovery key's symbols, as people type it: in upper case, without
 * dashes and spaces, with O read as 0 and I or L as 1.
 */
static void
recovery_symbols(const char *s, char *out, size_t outsize)
{
	size_t n;
	int c;

	for (n = 0; *s != '\0' && n < outsize - 1; s++) {
		c = toupper((unsigned char)*s);
		if (c == '-' || c == ' ' || c == '\t')
			continue;
		if (c == 'O')
			c = '0';
		else if (c == 'I' || c == 'L')
			c = '1';
		out[n++] = (char)c;
	}
	out[n] = '\0';
}

/*
 * Ask for the end of the recovery key just shown, to check it was
 * written down.  Without an answer, or after three wrong ones, say how
 * to make another, and go on: sign-in mustn't stop here.
 */
static void
check_written_down(pam_handle_t *pamh, const char *user, const char *shown)
{
	char want[RECOVERY_SIZE], got[RECOVERY_SIZE], discard[128], *resp;
	size_t len;
	int i, right;

	recovery_symbols(shown, want, sizeof(want));
	len = strlen(want);
	right = 0;
	for (i = 0; i < TYPE_BACK_TRIES && len >= TYPE_BACK_CHARS; i++) {
		resp = NULL;
		if (pam_prompt(pamh, PAM_PROMPT_ECHO_ON, &resp, "%s",
		    TYPE_BACK_PROMPT) != PAM_SUCCESS || resp == NULL)
			break;
		recovery_symbols(resp, got, sizeof(got));
		explicit_bzero(resp, strlen(resp));
		free(resp);
		if (strcmp(got, want + len - TYPE_BACK_CHARS) == 0) {
			right = 1;
			break;
		}
		if (i < TYPE_BACK_TRIES - 1)
			(void)pam_info(pamh, "That isn't how it ends. Here it "
			    "is again; check what you wrote:\n\n  %s\n", shown);
	}
	if (right) {
		(void)pam_info(pamh, "That's right.");
		/* So it isn't asked about at a later sign-in. */
		(void)run_helper(pamh, "checked", user, shown, strlen(shown),
		    discard, sizeof(discard), NULL, 0);
	} else
		(void)pam_info(pamh, "Make a new recovery key once you can "
		    "write it down: ut encryption new-recovery-key %s", user);
	explicit_bzero(want, sizeof(want));
	explicit_bzero(got, sizeof(got));
}

PAM_EXTERN int
pam_sm_setcred(pam_handle_t *pamh __unused, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	return (PAM_IGNORE);
}

/*
 * With "unlock", last in the account chain, after the modules that can
 * refuse the account, as "requisite": unlock the home folder with the key
 * the auth step opened, if it's still locked.  sshd's keyboard-interactive
 * authentication runs the account chain in the same process as the auth
 * chain, but not the session's.
 */
PAM_EXTERN int
pam_sm_acct_mgmt(pam_handle_t *pamh, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	char out[512];
	const void *key;
	const char *user;

	if (openpam_get_option(pamh, "unlock") == NULL ||
	    pam_get_user(pamh, &user, NULL) != PAM_SUCCESS ||
	    !valid_user(user) ||
	    pam_get_data(pamh, KEY_DATA, &key) != PAM_SUCCESS || key == NULL)
		return (PAM_IGNORE);
	if (!home_mounted(user))
		(void)run_helper(pamh, "mount", user, key, strlen(key), out,
		    sizeof(out), NULL, 0);
	explicit_bzero(out, sizeof(out));
	(void)pam_set_data(pamh, KEY_DATA, NULL, NULL);
	return (PAM_IGNORE);
}

PAM_EXTERN int
pam_sm_open_session(pam_handle_t *pamh, int flags,
    int argc __unused, const char *argv[] __unused)
{
	char key[KEY_CHARS + 2], shown[RECOVERY_SIZE], *resp;
	const void *password;
	const char *user;
	int shown_key;

	if (pam_get_user(pamh, &user, NULL) != PAM_SUCCESS ||
	    !valid_user(user))
		return (PAM_IGNORE);
	shown_key = 0;
	if (pam_get_data(pamh, PASSWORD_DATA, &password) == PAM_SUCCESS &&
	    password != NULL) {
		/*
		 * Shown even with PAM_SILENT: signing in takes a while, the
		 * person must know not to turn off the computer, and the
		 * recovery key is shown only now.
		 */
		shown[0] = '\0';
		if (run_helper(pamh, "sign-in", user, password,
		    strlen(password), NULL, 0, shown, sizeof(shown)) ==
		    HELPER_SHOWN_KEY) {
			shown_key = 1;
			if (shown[0] != '\0')
				check_written_down(pamh, user, shown);
			else if (pam_prompt(pamh, PAM_PROMPT_ECHO_ON, &resp,
			    "Press Return once you have written it down. ") ==
			    PAM_SUCCESS)
				free(resp);
		}
		explicit_bzero(shown, sizeof(shown));
		if (has_file(pamh, "keys", DEFAULT_KEYS, user) &&
		    open_key(pamh, user, password, key, sizeof(key)) ==
		    HELPER_OK)
			(void)pam_set_item(pamh, PAM_AUTHTOK, key);
		explicit_bzero(key, sizeof(key));
		(void)pam_set_data(pamh, PASSWORD_DATA, NULL, NULL);
	} else if (has_data(pamh, KEY_FAILED_DATA)) {
		(void)pam_info(pamh, "Your home folder stays locked: it "
		    "doesn't open with the password you signed in with, so "
		    "the password must have been changed some other way. "
		    "Unlock it with the one before that: "
		    "ut encryption unlock %s", user);
		(void)pam_info(pamh, "Or set a new password with your "
		    "recovery key: ut encryption recover %s", user);
		(void)pam_set_data(pamh, KEY_FAILED_DATA, NULL, NULL);
	} else if (!has_data(pamh, KEY_OPENED_DATA) &&
	    has_file(pamh, "keys", DEFAULT_KEYS, user) &&
	    !home_mounted(user)) {
		/*
		 * Authentication didn't open the key: there was no password,
		 * as with an SSH key, or it was asked for in another process
		 * than this one, as sshd's keyboard-interactive does.
		 * pam_zfs_key has nothing to unlock the home folder with.
		 * /etc/profile.d/ut-home.sh asks for the password, if the
		 * shell reads it.
		 */
		(void)pam_info(pamh, "Your home folder is locked. Unlock it "
		    "with: ut encryption unlock %s", user);
		(void)pam_putenv(pamh, "UT_HOME_LOCKED=1");
	}
	(void)pam_set_data(pamh, KEY_OPENED_DATA, NULL, NULL);
	(void)pam_set_data(pamh, KEY_DATA, NULL, NULL);
	/* Ask about a recovery key that hasn't been checked for a while. */
	if (!shown_key && (flags & PAM_SILENT) == 0 &&
	    has_file(pamh, "keys", DEFAULT_KEYS, user))
		(void)run_helper(pamh, "check-in", user, "", 0, NULL, 0, NULL,
		    0);
	return (PAM_IGNORE);
}

PAM_EXTERN int
pam_sm_close_session(pam_handle_t *pamh __unused, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	return (PAM_IGNORE);
}

/*
 * After pam_unix: first make sure the current password, which it asked
 * for, opens the key, so the change can't leave the home folder opening
 * with another password than the account's; then lock the key with the
 * new password.
 */
PAM_EXTERN int
pam_sm_chauthtok(pam_handle_t *pamh, int flags,
    int argc __unused, const char *argv[] __unused)
{
	char key[KEY_CHARS + 2], *input;
	const void *old, *new;
	const char *user;
	size_t oldlen, newlen;
	int r;

	if (pam_get_user(pamh, &user, NULL) != PAM_SUCCESS ||
	    !has_file(pamh, "keys", DEFAULT_KEYS, user))
		return (PAM_IGNORE);
	/* pam_unix doesn't ask root for the current password. */
	if (pam_get_item(pamh, PAM_OLDAUTHTOK, &old) != PAM_SUCCESS ||
	    old == NULL || *(const char *)old == '\0') {
		(void)pam_error(pamh, "%s's home folder is encrypted, and opens "
		    "with the current password, which wasn't asked for, so the "
		    "password wasn't changed. Change it with: "
		    "ut user set-password %s --current-password", user, user);
		return (PAM_AUTHTOK_ERR);
	}

	if (flags & PAM_PRELIM_CHECK) {
		r = open_key(pamh, user, old, key, sizeof(key));
		explicit_bzero(key, sizeof(key));
		switch (r) {
		case HELPER_OK:
			return (PAM_SUCCESS);
		case HELPER_WRONG:
			(void)pam_error(pamh, "The home folder doesn't open with "
			    "the current password, so the password wasn't "
			    "changed. Set a new one with the recovery key: "
			    "ut encryption recover %s", user);
			break;
		default:
			(void)pam_error(pamh, "The home folder's key couldn't be "
			    "read, so the password wasn't changed.");
		}
		return (PAM_AUTHTOK_ERR);
	}

	if ((flags & PAM_UPDATE_AUTHTOK) == 0)
		return (PAM_IGNORE);
	if (pam_get_item(pamh, PAM_AUTHTOK, &new) != PAM_SUCCESS ||
	    new == NULL)
		return (PAM_AUTHTOK_ERR);
	oldlen = strlen(old);
	newlen = strlen(new);
	if ((input = malloc(oldlen + 1 + newlen)) == NULL)
		return (PAM_BUF_ERR);
	memcpy(input, old, oldlen + 1);
	memcpy(input + oldlen + 1, new, newlen);
	r = run_helper(pamh, "rekey", user, input, oldlen + 1 + newlen, key,
	    sizeof(key), NULL, 0);
	explicit_bzero(input, oldlen + 1 + newlen);
	free(input);
	explicit_bzero(key, sizeof(key));
	if (r == HELPER_OK)
		return (PAM_SUCCESS);
	(void)pam_error(pamh, "The password was changed, but the home folder's "
	    "key couldn't be locked with it, so the home folder opens only "
	    "with the old one. Set the password again with the recovery key, "
	    "which puts that right: ut encryption recover %s", user);
	return (PAM_AUTHTOK_ERR);
}

PAM_MODULE_ENTRY("pam_ut_home");
