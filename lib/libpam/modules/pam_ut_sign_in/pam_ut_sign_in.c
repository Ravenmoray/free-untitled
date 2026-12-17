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
 * Encrypts a person's home folder as they sign in, when they or an
 * administrator asked for that with "ut encryption on NAME --at-sign-in".
 * The system services record the request as a file named after the
 * account in /var/db/utd/encrypt-at-sign-in.
 *
 * OpenPAM forgets the password once authentication is over, so for a
 * person whose home folder is waiting to be encrypted, the auth step
 * keeps a copy.  The session step hands it to the helper, which asks
 * the system services to encrypt the home folder, shows the person what
 * the helper prints, and then makes the password available to the
 * modules after it again: pam_zfs_key unlocks the newly encrypted home
 * folder with it.  For everyone else, both steps do nothing.
 */

#include <sys/types.h>
#include <sys/stat.h>
#include <sys/wait.h>

#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define PAM_SM_AUTH
#define PAM_SM_SESSION

#include <security/pam_appl.h>
#include <security/pam_modules.h>
#include <security/openpam.h>

#define DEFAULT_REQUESTS	"/var/db/utd/encrypt-at-sign-in"
#define DEFAULT_HELPER		"/usr/local/libexec/ut-sign-in"
#define PASSWORD_DATA		"pam_ut_sign_in_password"

static void
free_password(pam_handle_t *pamh __unused, void *data, int status __unused)
{
	explicit_bzero(data, strlen(data));
	free(data);
}

/* Is the person's home folder waiting to be encrypted at sign-in? */
static int
requested(pam_handle_t *pamh, const char *user)
{
	char path[PATH_MAX];
	struct stat st;
	const char *dir;

	if (*user == '\0' || strchr(user, '/') != NULL ||
	    strcmp(user, ".") == 0 || strcmp(user, "..") == 0)
		return (0);
	if ((dir = openpam_get_option(pamh, "requests")) == NULL)
		dir = DEFAULT_REQUESTS;
	if (snprintf(path, sizeof(path), "%s/%s", dir, user) >=
	    (int)sizeof(path))
		return (0);
	return (lstat(path, &st) == 0 && S_ISREG(st.st_mode));
}

/* Show the person one line the helper printed. */
static void
show(pam_handle_t *pamh, const char *line)
{
	(void)pam_info(pamh, "%s", line);
}

/*
 * Run the helper with the password on its standard input, and show what
 * it prints as it prints it.  It takes as long as copying the home
 * folder does.
 */
static void
run_helper(pam_handle_t *pamh, const char *helper, const char *user,
    const char *password)
{
	struct sigaction ign, opipe;
	char line[PAM_MAX_MSG_SIZE], buf[512];
	char *env[2] = { NULL, NULL };
	size_t len;
	ssize_t n;
	pid_t pid;
	int in[2] = { -1, -1 }, out[2] = { -1, -1 }, status, i, r;

	if (asprintf(&env[0], "PAM_USER=%s", user) < 0) {
		openpam_log(PAM_LOG_ERROR, "asprintf(): %m");
		return;
	}
	if (pipe(in) != 0 || pipe(out) != 0) {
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
		    dup2(out[1], STDOUT_FILENO) == -1)
			_exit(127);
		i = open("/dev/null", O_WRONLY);
		if (i == -1 || dup2(i, STDERR_FILENO) == -1)
			_exit(127);
		closefrom(STDERR_FILENO + 1);
		execle(helper, helper, (char *)NULL, env);
		_exit(127);
	}
	(void)close(in[0]);
	(void)close(out[1]);
	in[0] = out[1] = -1;

	/* A password is far smaller than a pipe holds, so this won't block. */
	(void)write(in[1], password, strlen(password));
	(void)close(in[1]);
	in[1] = -1;

	len = 0;
	for (;;) {
		n = read(out[0], buf, sizeof(buf));
		if (n == -1 && errno == EINTR)
			continue;
		if (n <= 0)
			break;
		for (i = 0; i < n; i++) {
			if (buf[i] == '\n' || len == sizeof(line) - 1) {
				line[len] = '\0';
				show(pamh, line);
				len = 0;
				if (buf[i] == '\n')
					continue;
			}
			line[len++] = buf[i];
		}
	}
	if (len > 0) {
		line[len] = '\0';
		show(pamh, line);
	}
	while ((r = waitpid(pid, &status, 0)) == -1 && errno == EINTR)
		;
	(void)sigaction(SIGPIPE, &opipe, NULL);
	if (r == -1 || !WIFEXITED(status) || WEXITSTATUS(status) != 0)
		openpam_log(PAM_LOG_ERROR, "%s failed for %s", helper, user);
done:
	for (i = 0; i < 2; i++) {
		if (in[i] != -1)
			(void)close(in[i]);
		if (out[i] != -1)
			(void)close(out[i]);
	}
	free(env[0]);
}

PAM_EXTERN int
pam_sm_authenticate(pam_handle_t *pamh, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	const void *password;
	const char *user;
	char *copy;

	if (pam_get_user(pamh, &user, NULL) != PAM_SUCCESS ||
	    !requested(pamh, user))
		return (PAM_IGNORE);
	if (pam_get_item(pamh, PAM_AUTHTOK, &password) != PAM_SUCCESS ||
	    password == NULL)
		return (PAM_IGNORE);
	if ((copy = strdup(password)) == NULL)
		return (PAM_IGNORE);
	if (pam_set_data(pamh, PASSWORD_DATA, copy, free_password) !=
	    PAM_SUCCESS)
		free_password(pamh, copy, 0);
	return (PAM_IGNORE);
}

PAM_EXTERN int
pam_sm_setcred(pam_handle_t *pamh __unused, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	return (PAM_IGNORE);
}

PAM_EXTERN int
pam_sm_open_session(pam_handle_t *pamh, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	const void *password;
	const char *user, *helper;

	if (pam_get_data(pamh, PASSWORD_DATA, &password) != PAM_SUCCESS ||
	    password == NULL)
		return (PAM_IGNORE);
	if (pam_get_user(pamh, &user, NULL) == PAM_SUCCESS) {
		if ((helper = openpam_get_option(pamh, "helper")) == NULL)
			helper = DEFAULT_HELPER;
		/*
		 * Shown even with PAM_SILENT: signing in takes a while, and
		 * the person must know not to turn off the computer.
		 */
		run_helper(pamh, helper, user, password);
		(void)pam_set_item(pamh, PAM_AUTHTOK, password);
	}
	(void)pam_set_data(pamh, PASSWORD_DATA, NULL, NULL);
	return (PAM_IGNORE);
}

PAM_EXTERN int
pam_sm_close_session(pam_handle_t *pamh __unused, int flags __unused,
    int argc __unused, const char *argv[] __unused)
{
	return (PAM_IGNORE);
}

PAM_MODULE_ENTRY("pam_ut_sign_in");
