import pytest
from unittest.mock import MagicMock
from apps.landing import app as landing_app


class FakeFlag:
    def __init__(self, value, variant):
        self.value = value
        self.variant = variant


@pytest.fixture
def client():
    landing_app.app.config["TESTING"] = True
    with landing_app.app.test_client() as client:
        yield client


@pytest.fixture(autouse=True)
def reset_client():
    landing_app.set_flagsmith_client(None)
    yield
    landing_app.set_flagsmith_client(None)


def test_index_renders_served_variant(client):
    mock_fs = MagicMock()
    mock_fs.get_experiment_flag.return_value = FakeFlag(
        value="Benefit: Eliminate Deployment Fear & Ship 10x Faster",
        variant="benefit",
    )
    landing_app.set_flagsmith_client(mock_fs)

    response = client.get("/", headers={"X-Visitor-Id": "visitor_alpha"})
    assert response.status_code == 200
    html = response.data.decode("utf-8")
    assert 'data-variant="benefit"' in html
    assert "Benefit: Eliminate Deployment Fear & Ship 10x Faster" in html
    assert "visitor_alpha" in html

    mock_fs.get_experiment_flag.assert_called_once_with("landing_headline", "visitor_alpha")


def test_index_fallback_on_sdk_error(client):
    mock_fs = MagicMock()
    mock_fs.get_experiment_flag.side_effect = Exception("Flagsmith API unavailable")
    landing_app.set_flagsmith_client(mock_fs)

    response = client.get("/")
    assert response.status_code == 200
    html = response.data.decode("utf-8")
    assert 'data-variant="control"' in html
    assert "Control: Ship Features Safely with GitOps & Feature Flags" in html


def test_visitor_id_header_override(client):
    mock_fs = MagicMock()
    mock_fs.get_experiment_flag.return_value = FakeFlag("Control Headline", "control")
    landing_app.set_flagsmith_client(mock_fs)

    response = client.get("/", headers={"X-Visitor-Id": "custom_id_42"})
    assert response.status_code == 200
    assert "custom_id_42" in response.data.decode("utf-8")
    mock_fs.get_experiment_flag.assert_called_once_with("landing_headline", "custom_id_42")


def test_visitor_id_query_param_override(client):
    mock_fs = MagicMock()
    mock_fs.get_experiment_flag.return_value = FakeFlag("Control Headline", "control")
    landing_app.set_flagsmith_client(mock_fs)

    response = client.get("/?vid=query_user_99")
    assert response.status_code == 200
    assert "query_user_99" in response.data.decode("utf-8")
    mock_fs.get_experiment_flag.assert_called_once_with("landing_headline", "query_user_99")


def test_signup_click_records_event_for_same_identity(client):
    mock_fs = MagicMock()
    landing_app.set_flagsmith_client(mock_fs)

    response = client.post(
        "/signup-click",
        headers={"X-Visitor-Id": "test_identity_101"},
    )
    assert response.status_code == 200
    data = response.get_json()
    assert data["status"] == "ok"
    assert data["visitor_id"] == "test_identity_101"
    assert data["recorded"] is True

    mock_fs.track_event.assert_called_once_with("signup_clicked", identifier="test_identity_101")
    mock_fs.flush_events.assert_called_once()


def test_healthz(client):
    response = client.get("/healthz")
    assert response.status_code == 200
    data = response.get_json()
    assert data["status"] == "ok"
    assert data["app"] == "landing"
