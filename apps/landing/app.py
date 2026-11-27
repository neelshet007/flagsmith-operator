import os
import uuid
import logging
from flask import Flask, request, render_template, jsonify, make_response

logging.basicConfig(level=logging.INFO)
logger = logging.getLogger("landing_app")

DEFAULT_HEADLINE = "Control: Ship Features Safely with GitOps & Feature Flags"
DEFAULT_VARIANT = "control"
FEATURE_NAME = os.getenv("FLAGSMITH_FEATURE_NAME", "landing_headline")

app = Flask(__name__)

flagsmith_client = None

def load_local_env():
    env_file = os.path.join(os.path.dirname(__file__), "..", "..", "flagsmith", "local.env")
    if os.path.exists(env_file):
        try:
            with open(env_file, "r") as f:
                for line in f:
                    line = line.strip()
                    if line and not line.startswith("#") and "=" in line:
                        k, v = line.split("=", 1)
                        if k not in os.environ:
                            os.environ[k] = v
        except Exception:
            pass

def get_flagsmith_client():
    global flagsmith_client
    if flagsmith_client is not None:
        return flagsmith_client

    load_local_env()

    env_key = os.getenv("FLAGSMITH_ENV_KEY") or os.getenv("FLAGSMITH_ENVIRONMENT_KEY")
    if not env_key:
        logger.warning("FLAGSMITH_ENV_KEY not set; running in local fallback mode")
        return None

    api_url = os.getenv("FLAGSMITH_API_URL", "http://localhost:8000/api/v1/")
    events_url = os.getenv("FLAGSMITH_EVENTS_URL", "http://localhost:8000/api/")

    try:
        from flagsmith import Flagsmith
        from flagsmith.analytics import EventProcessorConfig

        epc = EventProcessorConfig(
            events_api_url=events_url,
            max_buffer_items=1000,
            flush_interval_seconds=0.1,
        )
        flagsmith_client = Flagsmith(
            environment_key=env_key,
            api_url=api_url,
            enable_events=True,
            event_processor_config=epc,
        )
        logger.info("Initialized Flagsmith client pointing to %s and events %s", api_url, events_url)
    except Exception as e:
        logger.error("Failed to initialize Flagsmith client: %s", e)
        flagsmith_client = None

    return flagsmith_client

def set_flagsmith_client(client):
    global flagsmith_client
    flagsmith_client = client

def extract_visitor_id(req):
    # 1. Header override for deterministic scripting
    vid = req.headers.get("X-Visitor-Id")
    if vid:
        return vid.strip(), False
    # 2. Query param override
    vid = req.args.get("vid")
    if vid:
        return vid.strip(), False
    # 3. Cookie
    vid = req.cookies.get("visitor_id")
    if vid:
        return vid.strip(), False
    # 4. Generate new UUID
    return f"anon_{uuid.uuid4().hex[:12]}", True

@app.route("/")
def index():
    visitor_id, is_new = extract_visitor_id(request)
    client = get_flagsmith_client()

    headline = DEFAULT_HEADLINE
    variant = DEFAULT_VARIANT

    if client:
        try:
            flag = client.get_experiment_flag(FEATURE_NAME, visitor_id)
            if flag and flag.value:
                headline = flag.value
                variant = getattr(flag, "variant", None) or "control"
        except Exception as e:
            logger.warning("Flagsmith SDK error for visitor %s: %s; falling back to default headline", visitor_id, e)
            headline = DEFAULT_HEADLINE
            variant = DEFAULT_VARIANT

    resp = make_response(render_template("index.html", headline=headline, variant=variant, visitor_id=visitor_id))
    if is_new:
        resp.set_cookie("visitor_id", visitor_id, max_age=3600*24*30, httponly=False)
    return resp

@app.route("/signup-click", methods=["POST"])
def signup_click():
    visitor_id, _ = extract_visitor_id(request)
    if request.is_json:
        data = request.get_json(silent=True) or {}
        if data.get("visitor_id"):
            visitor_id = data["visitor_id"]

    client = get_flagsmith_client()
    event_recorded = False

    if client:
        try:
            client.track_event("signup_clicked", identifier=visitor_id)
            client.flush_events()
            event_recorded = True
            logger.info("Recorded signup_clicked event for identity: %s", visitor_id)
        except Exception as e:
            logger.error("Failed to record event for identity %s: %s", visitor_id, e)

    return jsonify({
        "status": "ok",
        "visitor_id": visitor_id,
        "event": "signup_clicked",
        "recorded": event_recorded,
    })

@app.route("/healthz")
def healthz():
    return jsonify({"status": "ok", "app": "landing", "feature": FEATURE_NAME})

if __name__ == "__main__":
    port = int(os.getenv("PORT", "8080"))
    app.run(host="0.0.0.0", port=port)
