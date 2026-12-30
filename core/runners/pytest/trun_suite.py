"""What trun adds to a pytest with workers (docs/specs/0015-share-a-suite.md).

It asks trun whose each test file is before running its first test and leaves the ones that another
machine is running, and tells it how each test ended. It never changes what pytest writes. If
anything here fails, the suite runs as if this were not there; the run that helps another one stops.
"""
import hashlib
import json
import os
import select
import socket
import sys
import time
import warnings

import pytest

# Taken now: a test may replace them.
_read, _write, _poll, _now, _dumps = os.read, os.write, select.poll, time.monotonic, json.dumps
_getpid, _socket, _connect = os.getpid, socket.socket, socket.socket.connect

NAME = "TRUN_SUITE"
TOLD = os.environ.get(NAME)
HERE = os.path.dirname(os.path.abspath(__file__))
OURS = (("PYTEST_ADDOPTS", "-p " + __name__, " "), ("PYTHONPATH", HERE, os.pathsep))
ANSWER = 1.0  # seconds; then the main run goes on by itself, and the helper stops

# Options that change nothing that matters here, by the name pytest gives them. Any other one only
# passes with its default value.
HARMLESS = frozenset(
    """verbose quiet showlocals tbstyle reportchars disable_warnings no_header no_summary capture color
    code_highlight markexpr keyword file_or_dir numprocesses maxprocesses tx plugins pythonwarnings
    strict strict_markers strict_config override_ini importmode rootdir inifilename ignore ignore_glob deselect
    confcutdir noconftest runxfail assertmode log_level log_cli_level log_format log_date_format
    log_cli_format log_cli_date_format show_capture fold_skipped xfail_tb testrunuid
    dist doctestmodules asyncio_mode timeout timeout_method itv ds dc reuse_db create_db
    no_migrations version help""".split()
)
SPREADS = ("load", "loadscope", "loadfile", "worksteal")

# Settings of the project, the same.
SETTINGS = frozenset(
    """addopts testpaths python_files python_classes python_functions markers filterwarnings
    norecursedirs minversion required_plugins pythonpath xfail_strict usefixtures strict
    strict_markers strict_config strict_xfail strict_parametrization_ids empty_parameter_set_mark
    console_output_style consider_namespace_packages collect_imported_tests enable_assertion_pass_hook
    junit_family cache_dir tmp_path_retention_count tmp_path_retention_policy faulthandler_timeout
    truncation_limit_lines truncation_limit_chars verbosity_assertions verbosity_test_cases
    verbosity_subtests log_cli log_level log_format log_date_format log_cli_level log_cli_format
    log_cli_date_format asyncio_mode asyncio_default_fixture_loop_scope
    asyncio_default_test_loop_scope asyncio_debug anyio_mode django_settings_module
    django_find_project django_debug_mode python_paths env timeout timeout_method timeout_func_only
    mock_traceback_monkeypatch mock_use_standalone_module""".split()
)

# Packages that, with their options as they come, only add fixtures, marks or options.
PACKAGES = frozenset(
    """pytest pytest-xdist pytest-asyncio anyio pytest-mock pytest-django pytest-env pytest-dotenv
    pytest-timeout pytest-httpx pytest-aiohttp pytest-cov pytest-metadata pytest-html pytest-socket
    pytest-freezer pytest-freezegun pytest-datadir pytest-lazy-fixture pytest-lazy-fixtures
    pytest-factoryboy pytest-forked pytest-instafail pytest-responses pytest-tornasync pytest-trio
    respx requests-mock faker hypothesis time-machine""".split()
)

# A conftest or a plugin that is not one of those packages and has one of these may write a report
# with half of the tests, or run them in its own way. Of the first, the project can say that it does not
# matter.
SUMS_UP = ("pytest_sessionfinish", "pytest_unconfigure", "pytest_terminal_summary", "pytest_runtest_logreport")
OWN_WAY = ("pytest_runtestloop", "pytest_runtest_protocol")


class Line:
    """The connection with trun. It uses nothing that a test could have forbidden."""

    def __init__(self, path):
        s = _socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(ANSWER)
        _connect(s, path)
        s.settimeout(None)
        self.fd, self.rest, self.pid = s.detach(), b"", _getpid()

    def tell(self, **what):
        if self.fd < 0 or self.pid != _getpid():  # a test may leave a copy of this process behind
            return False
        b = _dumps(what).encode() + b"\n"
        try:
            while b:
                b = b[_write(self.fd, b) :]
        except OSError:
            self.fd = -1
        return self.fd >= 0

    def ask(self, **what):
        """The answer, or None if there is none in time: from then on there is no asking."""
        if not self.tell(**what):
            return None
        limit = _now() + ANSWER
        p = _poll()
        p.register(self.fd, select.POLLIN)
        while b"\n" not in self.rest:
            left = limit - _now()
            try:
                b = _read(self.fd, 4096) if left > 0 and p.poll(left * 1000) else b""
            except OSError:
                b = b""
            if not b:
                self.fd = -1
                return None
            self.rest += b
        line, self.rest = self.rest.split(b"\n", 1)
        return line.decode()


class Mute:
    """With no connection the helper runs nothing."""

    def tell(self, **what):
        return False

    def ask(self, **what):
        return None


def file_of(nodeid):
    return nodeid.split("::", 1)[0]


def options_of(config):
    """Why the options and the settings do not let this suite be shared."""
    why = []
    parser = config._parser.optparser
    for name, value in vars(config.option).items():
        if name not in HARMLESS and value != parser.get_default(name) and value:
            why.append("option " + name)
    given = [x.split("=", 1)[0] for x in config.getoption("override_ini", None) or []]
    for name in list(config.inicfg) + given:
        if str(name).strip().lower() not in SETTINGS:
            why.append("setting " + str(name))
    spread = config.getoption("dist", "no")
    if spread not in SPREADS:
        why.append("dist " + str(spread))
    return why


def plugins_of(config):
    """Why what is loaded does not let this suite be shared."""
    why = []
    manager = config.pluginmanager
    # xdist runs its worker as __channelexec__; and the packages register objects of their own.
    known, roots = {}, {"_pytest", "xdist", "pluggy", "__channelexec__", __name__}
    for plugin, dist in manager.list_plugin_distinfo():
        roots.add(str(getattr(plugin, "__name__", type(plugin).__module__)).split(".")[0])
        name = (getattr(dist, "project_name", "") or dist.metadata["Name"]).lower().replace("_", "-")
        known[id(plugin)] = name
        if name not in PACKAGES:
            why.append("plugin " + name)
    for name, plugin in manager.list_name_plugin():
        if plugin is None or id(plugin) in known or getattr(plugin, "__name__", "") == __name__:
            continue
        where = getattr(plugin, "__module__", None) or getattr(plugin, "__name__", "") or type(plugin).__module__
        if str(where).split(".")[0] in roots:
            continue
        root = str(config.rootpath) + os.sep
        name = str(name)[len(root) :] if str(name).startswith(root) else name
        if not HOOKS:
            why.extend("hook %s in %s" % (hook, name) for hook in SUMS_UP if hasattr(plugin, hook))
        why.extend("%s in %s" % (hook, name) for hook in OWN_WAY if hasattr(plugin, hook))
    return why


def why_not(*looks):
    """Everything that does not let this suite be shared. What pytest says of what is asked here is not
    about the project, and it is not shown."""
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        try:
            return [w for look, config in looks for w in look(config)]
        except Exception as e:
            return ["not known: %r" % (e,)]


def teardown_of(session):
    """How pytest tears down what the next test does not need; None if this one does it in another way."""
    f = getattr(getattr(session, "_setupstate", None), "teardown_exact", None)
    try:
        code = f.__func__.__code__
        return f if code.co_varnames[: code.co_argcount] == ("self", "nextitem") else None
    except AttributeError:
        return None


class Worker:
    """In each process that runs tests."""

    def __init__(self, line, helper):
        self.line, self.helper, self.file, self.mine = line, helper, None, True

    @pytest.hookimpl(trylast=True)
    def pytest_collection_finish(self, session):
        files = {}
        for item in session.items:
            files.setdefault(file_of(item.nodeid), []).append(item.nodeid)
        why = why_not((plugins_of, session.config))
        if teardown_of(session) is None:
            why.append("this pytest tears down in another way")
        if any(len(set(ns)) < len(ns) for ns in files.values()):
            why.append("a test is collected twice")
        self.line.tell(
            t="collected",
            files={f: [len(ns), hashlib.sha256("\n".join(ns).encode()).hexdigest()[:16]] for f, ns in files.items()},
            why=why,
        )

    def whose(self, file):
        answer = self.line.ask(t="claim", file=file)
        if answer is None:
            return not self.helper
        return answer == "yes"

    @pytest.hookimpl(tryfirst=True)
    def pytest_runtest_protocol(self, item, nextitem):
        file = file_of(item.nodeid)
        if file != self.file:
            self.file, self.mine = file, self.whose(file)
        if self.mine:
            return None
        self.leave(item, nextitem)
        return True

    def leave(self, item, nextitem):
        """It is run by the other one: here, only what the next test does not need is torn down."""
        teardown = teardown_of(item.session)
        if teardown is None:
            return
        call = pytest.CallInfo.from_call(lambda: teardown(nextitem), "teardown")
        if call.excinfo is not None:
            self.line.tell(t="torn")
            item.ihook.pytest_runtest_logreport(report=pytest.TestReport.from_item_and_call(item, call))


class Results:
    """In the process that gathers the results."""

    def __init__(self, line, spreads, told):
        self.line, self.spreads, self.told, self.open = line, spreads, told, {}

    @pytest.hookimpl(trylast=True)
    def pytest_sessionstart(self):
        if self.spreads:  # xdist launches its workers right after this
            put_on(self.told)

    @pytest.hookimpl(tryfirst=True)
    def pytest_collection(self, session):
        # Now, and not before: a conftest may have put here, and in no worker, the one that writes a report.
        why = why_not((options_of, session.config), (plugins_of, session.config)) if self.spreads else ["one process"]
        self.line.tell(t="hello", why=why, workers=len(session.config.getoption("tx", None) or []))

    @pytest.hookimpl(trylast=True)
    def pytest_runtest_logreport(self, report):
        when, name = report.when, report.nodeid
        if when not in ("setup", "call", "teardown"):  # the worker that had it died
            self.open.pop(name, None)
            self.line.tell(t="done", name=name, how="broken", ms=0)
            return
        if when == "teardown" and name not in self.open:
            if report.failed:  # the worker says it too, unless its own connection is gone
                self.line.tell(t="torn")
            return  # of one that was left to the other
        how, ms = self.open.get(name, ("passed", 0.0))
        ms += getattr(report, "duration", 0.0) * 1000
        if report.failed:
            how = "failed" if when == "call" and how != "broken" else "broken"
        elif report.skipped and how == "passed":
            how = "expected" if hasattr(report, "wasxfail") else "skipped"
        if when != "teardown":
            self.open[name] = (how, ms)
            return
        self.open.pop(name, None)
        self.line.tell(t="done", name=name, how=how, ms=int(ms))

    @pytest.hookimpl(trylast=True)
    def pytest_sessionfinish(self, exitstatus):
        self.line.tell(t="finish", code=int(exitstatus))


def take_off(told):
    """The environment, as whoever launched this pytest had it, before any conftest looks at it: what it
    sets there is for its tests, and a pytest that a test launches gets nothing of this."""
    for name, ours, sep in OURS:
        now, old = os.environ.get(name, ""), told.get(name)
        if now != (ours + sep + old if old else ours):  # xdist adds a folder of its own
            for piece in (ours + sep, sep + ours, ours):
                if piece in now:
                    old = now.replace(piece, "", 1)
                    break
            else:
                old = now or old
        if old is None:
            os.environ.pop(name, None)
        else:
            os.environ[name] = old
    os.environ.pop(NAME, None)


def put_on(told):
    """For the workers, also the ones that take the place of one that dies, on top of what there is now."""
    told = dict(told, parent=_getpid())
    for name, ours, sep in OURS:
        old = os.environ.get(name)
        told.pop(name, None)
        if old is not None:
            told[name] = old
        os.environ[name] = ours + sep + old if old else ours
    os.environ[NAME] = json.dumps(told)


@pytest.hookimpl(tryfirst=True)
def pytest_configure(config):
    try:
        told = json.loads(TOLD)
    except (TypeError, ValueError):
        return
    worker = hasattr(config, "workerinput")
    spreads = not worker and config.getoption("dist", "no") != "no"
    nested = not worker and "parent" in told  # launched by the one that has it, and it is not one of its workers
    if nested or not spreads:  # the one that has workers keeps it: xdist gives it to them
        sys.path[:] = [p for p in sys.path if p != HERE]
    if nested:
        return
    try:
        line = Line(told["socket"])
    except KeyboardInterrupt:
        raise
    except BaseException:  # also what a conftest has put to forbid the network
        line = None
    if worker:
        if line is not None or told.get("helper"):
            config.pluginmanager.register(Worker(line or Mute(), bool(told.get("helper"))), "trun-worker")
        return
    if line is not None or told.get("helper"):
        config.pluginmanager.register(Results(line or Mute(), spreads, told), "trun-results")


def tried(told):
    """trun looks at whether this interpreter loads this, before adding it to a run."""
    if told.get("tries"):
        Line(told["socket"]).tell(t="hello", why=[], workers=0)


HOOKS = False  # whether the ones of the project do not matter
try:
    if TOLD:
        HOOKS = bool(json.loads(TOLD).get("hooks"))
        take_off(json.loads(TOLD))
        tried(json.loads(TOLD))
except (KeyError, ValueError, OSError):
    pass
