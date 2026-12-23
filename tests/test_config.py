"""Settings, board rules and credentials, as an operator writes them."""

import datetime

import pytest

from vikunja_agent_mcp.actors import EnvCredentials, choose_actor
from vikunja_agent_mcp.config import BoardPolicy, PullRequests, Settings, Severity, read_config
from vikunja_agent_mcp.errors import ConfigError, VikunjaError


def test_an_empty_environment_gives_a_plain_local_vikunja() -> None:
    settings = Settings.from_env({})
    assert settings == Settings()
    assert settings.timezone is datetime.UTC
    policy = BoardPolicy.from_mapping(read_config(""))
    assert policy.labels.allowed == ()
    assert policy.lanes.not_ready == ("Doing",)
    assert [one.lane for one in policy.severities.values()] == [None] * 4


def test_settings_come_from_the_environment() -> None:
    settings = Settings.from_env(
        {
            "VIKUNJA_URL": "https://vikunja.example.com/tasks/",
            "VIKUNJA_TZ": "Europe/Paris",
            "VIKUNJA_TIMEOUT": "2.5",
            "VIKUNJA_DEADLINE": "9",
            "VIKUNJA_MCP_PINNED_PROJECT": " Demo ",
            "VIKUNJA_MCP_PINNED_ACTOR": "alex",
            "VIKUNJA_MCP_ADMIN_TOOLS": "true",
        }
    )
    assert (settings.url, str(settings.timezone)) == (
        "https://vikunja.example.com/tasks",
        "Europe/Paris",
    )
    assert (settings.timeout, settings.deadline) == (2.5, 9)
    assert (settings.pinned_project, settings.pinned_actor) == ("Demo", "alex")
    assert settings.admin_tools is True


@pytest.mark.parametrize(
    ("name", "value"),
    [
        ("VIKUNJA_URL", "vikunja.example.com"),
        ("VIKUNJA_URL", "ftp://vikunja.example.com"),
        ("VIKUNJA_URL", "https://alex:secret@vikunja.example.com"),
        ("VIKUNJA_URL", "https://vikunja.example.com/?a=b"),
        ("VIKUNJA_URL", "https://vikunja.example.com:port"),
        ("VIKUNJA_TZ", "Mars/Olympus"),
        ("VIKUNJA_TIMEOUT", "0"),
        ("VIKUNJA_DEADLINE", "soon"),
        ("VIKUNJA_DEADLINE", "inf"),
        ("VIKUNJA_MCP_ADMIN_TOOLS", "maybe"),
    ],
)
def test_an_unusable_setting_is_refused_by_name(name: str, value: str) -> None:
    with pytest.raises(ConfigError, match=name) as refused:
        Settings.from_env({name: value})
    assert "secret" not in str(refused.value)


def test_a_config_file_replaces_the_rules_it_states(tmp_path) -> None:
    path = tmp_path / "board.toml"
    path.write_text(
        """
        project = "Demo"
        [labels]
        allowed = ["bug", "docs"]
        [lanes]
        in_progress = "In Progress"
        blocking = ["On Hold"]
        [severities.high]
        priority = 5
        lane = "Now"
        """
    )
    policy = BoardPolicy.from_mapping(read_config(str(path)))
    assert (policy.project, policy.labels.allowed) == ("Demo", ("bug", "docs"))
    assert policy.labels.bug == "bug"
    assert policy.lanes.not_ready == ("In Progress", "On Hold")
    assert policy.severities == {"HIGH": Severity(priority=5, lane="Now")}


@pytest.mark.parametrize(
    ("raw", "named"),
    [
        ({"projct": "Demo"}, "projct"),
        ({"labels": {"colour": "red"}}, "labels.colour"),
        ({"labels": {"allowed": "bug"}}, "labels.allowed"),
        ({"labels": {"bug": " "}}, "labels.bug"),
        ({"labels": ["bug"]}, "labels"),
        ({"lanes": {"severity_needs_bug": 1}}, "lanes.severity_needs_bug"),
        ({"severities": {}}, "severities"),
        ({"severities": {"P0": {"lane": "Now"}}}, "severities.P0"),
        ({"severities": {"P0": {"priority": True}}}, "severities.P0.priority"),
        ({"severities": {"P0": {"priority": 6}}}, "severities.P0.priority"),
        ({"severities": {"A": {"priority": 1}, "B": {"priority": 1}}}, "own priority"),
    ],
)
def test_a_mistake_in_the_config_file_is_refused_by_name(raw: dict, named: str) -> None:
    with pytest.raises(ConfigError, match=named):
        BoardPolicy.from_mapping(raw)


def test_an_unreadable_config_file_is_a_config_error(tmp_path) -> None:
    broken = tmp_path / "broken.toml"
    broken.write_text("project = ")
    for path in (broken, tmp_path / "missing.toml"):
        with pytest.raises(ConfigError, match=path.name):
            read_config(str(path))


@pytest.mark.parametrize(
    ("reference", "expected"),
    [
        ("example/app#12", "example/app#12"),
        (" https://github.com/example/app/pull/12 ", "example/app#12"),
        ("https://github.com/example/app/pull/12/files#diff-1", "example/app#12"),
        ("https://forge.example.com:3000/example/app/pulls/12", "example/app#12"),
        ("https://gitlab.com/group/team/app/-/merge_requests/12", "group/team/app#12"),
        ("app#12", None),
        ("example/app", None),
        ("https://github.com/example/app/issues/12", None),
        ("https://github.com/example/app/pull/12 and more", None),
    ],
)
def test_pull_request_references_have_one_form(reference: str, expected: str | None) -> None:
    if expected:
        assert PullRequests().normalize(reference) == expected
    else:
        with pytest.raises(VikunjaError, match="PR_REF_INVALID"):
            PullRequests().normalize(reference)


def test_configured_repositories_limit_pull_requests() -> None:
    rules = PullRequests(repositories=("example/app",))
    assert rules.normalize("Example/App#1") == "Example/App#1"
    with pytest.raises(VikunjaError, match="PR_REF_INVALID"):
        rules.normalize("other/app#1")


def test_one_token_is_enough_for_one_actor() -> None:
    credentials = EnvCredentials({"VIKUNJA_TOKEN": "tk_demo"})
    token = credentials.token(choose_actor(credentials, None))
    assert (token.value, token.name) == ("tk_demo", "VIKUNJA_TOKEN")
    assert "tk_demo" not in repr(token)


def test_each_configured_actor_has_their_own_token() -> None:
    table = {
        "alex": {"token_env": "ALEX_TOKEN", "username": "alex.doe", "display_name": "Alex"},
        "sam": {"token_env": "SAM_TOKEN"},
    }
    credentials = EnvCredentials({"ALEX_TOKEN": "tk_alex"}, table)
    alex, sam = choose_actor(credentials, "alex"), choose_actor(credentials, None, "sam")
    assert (alex.username, alex.display_name) == ("alex.doe", "Alex")
    assert (sam.username, sam.display_name) == ("sam", "sam")
    assert credentials.token(alex).value == "tk_alex"
    with pytest.raises(VikunjaError, match="SAM_TOKEN"):
        credentials.token(sam)


@pytest.mark.parametrize(
    ("requested", "pinned"), [(None, ""), ("kim", ""), ("alex", "sam"), (None, "kim")]
)
def test_a_call_never_guesses_who_it_acts_as(requested: str | None, pinned: str) -> None:
    table = {"alex": {"token_env": "A"}, "sam": {"token_env": "B"}}
    with pytest.raises(VikunjaError, match="actor"):
        choose_actor(EnvCredentials({}, table), requested, pinned)


@pytest.mark.parametrize(
    "table",
    [{}, [], {"alex": "A"}, {"alex": {}}, {"alex": {"token_env": "A", "token": "tk_demo"}}],
)
def test_an_unusable_actor_table_is_refused(table: object) -> None:
    with pytest.raises(ConfigError, match="actors") as refused:
        EnvCredentials({}, table)
    assert "tk_demo" not in str(refused.value)
