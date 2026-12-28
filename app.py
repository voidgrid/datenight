import json
import os
import random
import sqlite3
import string
import time
import yaml
from urllib.parse import urlencode
from flask import Flask, render_template, redirect, url_for, session, request
from flask_oidc import OpenIDConnect

def load_configuration(config_path='config.yaml'):
    try:
        with open(config_path, 'r') as file:
            return yaml.safe_load(file)
    except Exception as e:
        print(f"❌ FATAL: Error loading config: {e}")
        exit(1)

def scan_image_directories(actions_list):
    """Scans static/images/<action>/<level>/ into {action: {level: [filenames]}}.

    Level directories are plain integers (1, 2, 3, ...). Missing or empty
    level directories are simply absent from the result - the caller pools
    across levels, so gaps are fine.
    """
    IMAGE_BASE_PATH = os.path.join('static', 'images')
    image_files = {}
    print("🚀 Scanning image directories at startup...")
    for action in actions_list:
        action_path = os.path.join(IMAGE_BASE_PATH, action)
        try:
            if not os.path.isdir(action_path):
                continue
            levels = {}
            for entry in os.listdir(action_path):
                if not entry.isdigit():
                    continue
                level_path = os.path.join(action_path, entry)
                if not os.path.isdir(level_path):
                    continue
                files = [f for f in os.listdir(level_path) if not f.startswith('.')]
                if files:
                    levels[int(entry)] = files
            if levels:
                image_files[action] = levels
        except Exception:
            pass
    return image_files

config = load_configuration()
server_config = config.get('server', {})
debug_mode = server_config.get('debug', False)
secure_cookies = server_config.get('secure_cookies', True)

app = Flask(__name__)
app.config['SECRET_KEY'] = config.get('app_secret_key', os.urandom(24).hex())
app.config.update({
    'TESTING': debug_mode,
    'DEBUG': debug_mode,
    'SESSION_COOKIE_SECURE': secure_cookies,
    'OIDC_CLIENT_SECRETS': {
        'web': {
            'client_id': config.get('oidc', {}).get('client_id'),
            'client_secret': config.get('oidc', {}).get('client_secret'),
            'issuer': config.get('oidc', {}).get('issuer_url'),
            'redirect_uris': []
        }
    },
    'OIDC_SCOPES': ['openid', 'email', 'profile'],
    'OIDC_ID_TOKEN_COOKIE_SECURE': secure_cookies,
    'OIDC_CALLBACK_ROUTE': '/oidc-callback'
})

oidc_enabled = config.get('oidc', {}).get('enabled', False)
oidc = OpenIDConnect(app) if oidc_enabled else None

action_details = config.get('actions', {})
DESCRIPTIONS = {action: props['description'] for action, props in action_details.items()}
IMAGE_FILES = scan_image_directories(list(action_details.keys()))

PROGRESSION_CONFIG = config.get('progression', {})
ACTIONS_PER_LEVEL_PER_PLAYER = PROGRESSION_CONFIG.get('actions_per_level_per_player', 3)
NEW_LEVEL_MULTIPLIER = PROGRESSION_CONFIG.get('new_level_multiplier', 3)
MAX_LEVEL = 4

# --- PERSISTENCE ---
# Games are kept in memory for speed but mirrored to SQLite so state
# survives restarts/redeploys (e.g. a Sablier scale-to-zero). Each row is
# just the whole game dict as JSON - the game logic below only ever deals
# with plain dicts, so there's no separate schema to keep in sync.
DB_PATH = os.path.join('data', 'games.db')
STALE_GAME_SECONDS = 24 * 60 * 60  # prune games untouched for a day

def get_db():
    os.makedirs(os.path.dirname(DB_PATH), exist_ok=True)
    conn = sqlite3.connect(DB_PATH)
    conn.execute('''
        CREATE TABLE IF NOT EXISTS games (
            code TEXT PRIMARY KEY,
            data TEXT NOT NULL,
            updated_at INTEGER NOT NULL
        )
    ''')
    return conn

def load_games():
    conn = get_db()
    try:
        cutoff = int(time.time()) - STALE_GAME_SECONDS
        conn.execute('DELETE FROM games WHERE updated_at < ?', (cutoff,))
        conn.commit()
        rows = conn.execute('SELECT code, data FROM games').fetchall()
    finally:
        conn.close()
    return {code: json.loads(data) for code, data in rows}

def save_game(code):
    conn = get_db()
    try:
        conn.execute(
            'INSERT INTO games (code, data, updated_at) VALUES (?, ?, ?) '
            'ON CONFLICT(code) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at',
            (code, json.dumps(ACTIVE_GAMES[code]), int(time.time()))
        )
        conn.commit()
    finally:
        conn.close()

def delete_game(code):
    conn = get_db()
    try:
        conn.execute('DELETE FROM games WHERE code = ?', (code,))
        conn.commit()
    finally:
        conn.close()

# --- MULTIPLAYER SERVER STATE ---
ACTIVE_GAMES = load_games()

def generate_game_code():
    return ''.join(random.choices(string.ascii_uppercase + string.digits, k=5))

def _parse_clothing_count(raw):
    """Player-declared count of clothing items worn. Drives the per-target
    cap on any action whose max_uses_per_target is the sentinel 'clothing'
    (e.g. 'remove'). Anything non-numeric or negative becomes 0."""
    try:
        return max(0, int(raw))
    except (TypeError, ValueError):
        return 0

def _select_next_action(game):
    """Selects target and action for the CURRENT turn player."""
    actor = game['current_actor']
    
    possible_targets = [p for p in game['players'] if p != actor]
    target = random.choice(possible_targets) if possible_targets else actor
    game['target_player'] = target

    actor_skips = set(game.get('category_skips', {}).get(actor, []))
    target_uses = game.get('per_target_completions', {}).get(target, {})

    eligible_actions = {}
    for action, props in action_details.items():
        # Use GLOBAL game level
        is_level_eligible = props.get('level', 1) <= game['level']
        completions = game['global_completions'].get(action, 0)
        has_uses_left = completions < props.get('max_uses', float('inf'))

        per_target_cap = props.get('max_uses_per_target', float('inf'))
        if per_target_cap == 'clothing':
            per_target_cap = game.get('clothing_counts', {}).get(target, 0)
        per_target_left = target_uses.get(action, 0) < per_target_cap
        not_skipped = action not in actor_skips

        if is_level_eligible and has_uses_left and per_target_left and not_skipped:
            eligible_actions[action] = props

    weighted_eligible = []
    for action, props in eligible_actions.items():
        base_weight = props.get('weight', 1)
        action_level = props.get('level', 1)
        
        # Boost the weight of actions from the newly reached level
        if action_level == game['level'] and game['level'] > 1:
            final_weight = base_weight * NEW_LEVEL_MULTIPLIER
        else:
            final_weight = base_weight
            
        weighted_eligible.extend([action] * final_weight)
    
    if not weighted_eligible:
        game['current_action'] = "Finish"
        game['description'] = "The group has completed all available levels!"
        game['media_url'] = None
    else:
        chosen = random.choice(weighted_eligible)
        game['current_action'] = chosen
        game['description'] = DESCRIPTIONS.get(chosen, "")
        
        # Pool every image from level 1 up through the current game level -
        # higher-level images join the pool as the group progresses, but
        # nothing already available ever drops out. An empty pool (no
        # images sorted into any eligible level yet) just falls back to
        # the dark-grey #bkg_div background in style.css.
        levels_by_action = IMAGE_FILES.get(chosen, {})
        media_pool = [
            (level, filename)
            for level in range(1, game['level'] + 1)
            for filename in levels_by_action.get(level, [])
        ]
        if media_pool:
            media_level, media_name = random.choice(media_pool)
            game['media_url'] = f"images/{chosen}/{media_level}/{media_name}"
            game['media_type'] = 'video' if media_name.lower().endswith(('.webm', '.mp4')) else 'image'
        else:
            game['media_url'] = None

# --- ROUTES ---

@app.route('/healthz')
def healthz():
    return 'ok', 200

@app.route('/')
def index():
    return render_template('index.html')

@app.route('/host_login')
def host_login():
    """Starts the hosting process."""
    if oidc_enabled:
        return redirect(url_for('oidc_auth'))
    else:
        return render_template('host_setup.html')

if oidc_enabled:
    @app.route('/oidc_auth')
    @oidc.require_login
    def oidc_auth():
        # User is authenticated via OIDC. Now let them pick a name.
        # We grab their OIDC username to pre-fill the form, just in case they want to use it.
        default_name = oidc.user_getfield('preferred_username')
        return render_template('host_setup.html', default_name=default_name)

@app.route('/create_session', methods=['POST'])
def create_session():
    """Processes the host name and moves to dashboard."""
    # Security: Ensure OIDC users are actually logged in before they can create a session
    if oidc_enabled and not oidc.user_loggedin:
        return redirect(url_for('host_login'))

    name = request.form.get('player_name', '').strip()
    if not name:
        return "Name is required to host a session.", 400
    
    session['is_host'] = True
    session['player_name'] = name
    session['clothing_count'] = _parse_clothing_count(request.form.get('clothing_count'))
    return redirect(url_for('dashboard'))

@app.route('/join/<code>')
def join_link(code):
    code = code.upper()
    if code not in ACTIVE_GAMES:
        return "Invalid or expired session code. Go back and try again.", 404
    return render_template('index.html', prefill_code=code)

@app.route('/dashboard')
def dashboard():
    if not session.get('is_host'):
        return redirect(url_for('index'))
        
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        code = generate_game_code()
        ACTIVE_GAMES[code] = {
            "code": code,
            "host": session['player_name'],
            "status": "lobby",
            "players": [session['player_name']],
            "clothing_counts": {session['player_name']: session.get('clothing_count', 0)},
            # GLOBAL progression tracking
            "level": 1,
            "level_actor_progress": {},
            "global_completions": {},
            "per_target_completions": {},
            "category_skips": {},
            "current_actor": session['player_name'],
            "current_action": None,
            "target_player": None,
            "description": "",
            "media_url": None,
            "media_type": "image"
        }
        save_game(code)
        session['game_code'] = code

    return redirect(url_for('lobby'))

@app.route('/join_game', methods=['POST'])
def join_game():
    code = request.form.get('session_code', '').strip().upper()
    name = request.form.get('player_name', '').strip()
    
    if code not in ACTIVE_GAMES:
        return "Invalid session code.", 404
        
    game = ACTIVE_GAMES[code]
    if game['status'] != 'lobby':
        return "Game already in progress.", 403
        
    if name in game['players']:
        return "Name already taken.", 400
        
    game['players'].append(name)
    game.setdefault('clothing_counts', {})[name] = _parse_clothing_count(request.form.get('clothing_count'))
    save_game(code)

    session['game_code'] = code
    session['player_name'] = name
    session['is_host'] = False
    return redirect(url_for('lobby'))

@app.route('/lobby')
def lobby():
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        return redirect(url_for('index'))
        
    game = ACTIVE_GAMES[code]
    if game['status'] == 'playing':
        return redirect(url_for('main_app'))
        
    return render_template('lobby.html', game=game, current_user=session.get('player_name'), is_host=session.get('is_host'))

@app.route('/start_game', methods=['POST'])
def start_game():
    code = session.get('game_code')
    if code and code in ACTIVE_GAMES:
        game = ACTIVE_GAMES[code]
        if session.get('is_host'):
            game['status'] = 'playing'
            _select_next_action(game)
            save_game(code)
    return redirect(url_for('main_app'))

@app.route('/main')
def main_app():
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        return redirect(url_for('index'))
        
    game = ACTIVE_GAMES[code]
    if game['status'] == 'lobby':
        return redirect(url_for('lobby'))
        
    return render_template('main.html', game=game, current_user=session.get('player_name'))

@app.route('/next_action', methods=['POST'])
def next_action():
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        return redirect(url_for('index'))
        
    game = ACTIVE_GAMES[code]
    actor = game['current_actor']
    
    # Security: Only the active player can click buttons
    if session.get('player_name') != actor:
        return redirect(url_for('main_app'))

    decision = request.form.get('decision')

    # ONLY process progression and pass the turn if they clicked "Complete"
    if decision == 'complete':
        action = game['current_action']
        target = game['target_player']

        game.setdefault('global_completions', {})
        game['global_completions'][action] = game['global_completions'].get(action, 0) + 1

        # Per-target usage tracking (drives max_uses_per_target)
        ptc = game.setdefault('per_target_completions', {})
        ptc.setdefault(target, {})
        ptc[target][action] = ptc[target].get(action, 0) + 1

        # Progression: the level advances only once EVERY player has completed
        # at least ACTIONS_PER_LEVEL_PER_PLAYER actions since the last bump.
        if game['level'] < MAX_LEVEL:
            progress = game.setdefault('level_actor_progress', {})
            progress[actor] = progress.get(actor, 0) + 1
            if all(progress.get(p, 0) >= ACTIONS_PER_LEVEL_PER_PLAYER for p in game['players']):
                game['level'] += 1
                game['level_actor_progress'] = {}

        # NEW TURN SEQUENCE: Pass the turn to the player who was just the target
        if game['target_player'] in game['players']:
            game['current_actor'] = game['target_player']
        else:
            game['current_actor'] = random.choice(game['players'])
            
    # If decision is 'skip', it bypasses the block above. The actor stays the same!
    
    # Generate the next action/target (will reroll for the current actor if skipped)
    _select_next_action(game)
    save_game(code)
    return redirect(url_for('main_app'))

@app.route('/category_skip', methods=['POST'])
def category_skip():
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        return redirect(url_for('index'))

    game = ACTIVE_GAMES[code]
    actor = game['current_actor']

    # Security: Only the active player can retire their own categories
    if session.get('player_name') != actor:
        return redirect(url_for('main_app'))

    action = game['current_action']
    skips = game.setdefault('category_skips', {})
    actor_skips = skips.setdefault(actor, [])
    if action and action not in actor_skips:
        actor_skips.append(action)

    # Reroll a fresh action for the same actor
    _select_next_action(game)
    save_game(code)
    return redirect(url_for('main_app'))

@app.route('/level_up', methods=['POST'])
def level_up():
    code = session.get('game_code')
    if not code or code not in ACTIVE_GAMES:
        return redirect(url_for('index'))

    game = ACTIVE_GAMES[code]
    if session.get('is_host') and game['level'] < MAX_LEVEL:
        game['level'] += 1
        game['level_actor_progress'] = {}
        save_game(code)
    return redirect(url_for('main_app'))

@app.route('/leave_game', methods=['POST'])
def leave_game():
    code = session.get('game_code')
    name = session.get('player_name')
    
    if code and code in ACTIVE_GAMES:
        game = ACTIVE_GAMES[code]
        if name in game['players']:
            game['players'].remove(name)
        game.get('clothing_counts', {}).pop(name, None)
        game.get('level_actor_progress', {}).pop(name, None)

        if not game['players']:
            del ACTIVE_GAMES[code]
            delete_game(code)
        else:
            if game['current_actor'] == name:
                game['current_actor'] = random.choice(game['players'])
                _select_next_action(game)
            elif game['target_player'] == name:
                _select_next_action(game)
            save_game(code)

    session.pop('game_code', None)
    return redirect(url_for('index'))

@app.route('/end_game', methods=['POST'])
def end_game():
    code = session.get('game_code')
    if code and code in ACTIVE_GAMES and session.get('is_host'):
        del ACTIVE_GAMES[code]
        delete_game(code)
    session.pop('game_code', None)
    return redirect(url_for('index'))

@app.route('/reset', methods=['POST'])
def reset_game():
    code = session.get('game_code')
    if code and code in ACTIVE_GAMES and session.get('is_host'):
        game = ACTIVE_GAMES[code]
        game['global_completions'] = {}
        game['per_target_completions'] = {}
        game['category_skips'] = {}
        game['level'] = 1
        game['level_actor_progress'] = {}
        game['current_actor'] = game['players'][0]
        _select_next_action(game)
        save_game(code)
    return redirect(url_for('main_app'))

@app.route('/logout')
def logout():
    session.clear()
    return redirect(url_for('index'))

if __name__ == '__main__':
    server_config = config.get('server', {})
    app.run(host=server_config.get('host', '127.0.0.1'), port=server_config.get('port', 5000))
