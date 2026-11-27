(() => {
  const get = id => document.getElementById('demo-' + id);
  const puff = OPENWE_PUFF;
  const sprite = get('sprite');
  const status = get('status');
  const input = get('input');
  const output = get('output');
  const terminal = get('main').closest('.terminal');
  const motion = matchMedia('(prefers-reduced-motion: reduce)');
  const pixels = Array.from(puff.sprite.join(''));
  sprite.replaceChildren(...pixels.map(() => document.createElement('i')));

  let profile = true;
  let generation = 0;
  let timer = null;
  let frame = 0;
  let events = [];
  let screen = 'main';
  let menuOpen = false;
  let selection = 0;
  let choices = [];
  let savedRules = get('editor').value;
  let autorun = false;
  let animatePuff = true;
  let showPhrases = true;
  const history = [];
  let historyIndex = 0;
  const commands = OPENWE_COMMANDS.map(entry => [entry.command, entry.detail]);
  get('version').textContent = 'Openwe ' + OPENWE_DEMO_VERSION;
  get('help-commands').replaceChildren(...commands.map(([name, detail]) => {
    const row = document.createElement('div');
    const term = document.createElement('dt');
    const definition = document.createElement('dd');
    term.textContent = name;
    definition.textContent = ' — ' + detail;
    row.append(term, definition);
    return row;
  }));
  const busy = () => ['processing', 'connecting', 'disconnecting'].includes(status.dataset.state);

  function paint() {
    const colors = puff.palettes[status.dataset.state];
    pixels.forEach((pixel, i) => {
      const wave = timer !== null && pixel !== '4' && (i % 7 + Math.floor(i / 7) + frame) % 10 === 0;
      sprite.children[i].style.backgroundColor = pixel === '.' ? 'transparent' : colors[wave ? 0 : Number(pixel)];
    });
  }

  function animate() {
    clearInterval(timer);
    timer = null;
    if (animatePuff && !motion.matches && !document.hidden && busy()) {
      frame = 0;
      timer = setInterval(() => { frame = (frame + 1) % 10; paint(); }, 180);
    }
    paint();
  }

  function change(state, detail = '') {
    status.dataset.state = status.textContent = state;
    status.disabled = busy();
    get('phrase').textContent = puff.phrases[state][0];
    get('phrase').hidden = !showPhrases;
    output.hidden = true;
    get('detail').textContent = detail;
    get('detail').hidden = !detail;
    get('notice-actions').hidden = state !== 'failed';
    updateNotice();
    get('stop').disabled = state !== 'connected';
    get('retry').disabled = busy() || state === 'connected';
    animate();
    renderMenu();
  }

  function record(message) {
    events = [...events.slice(-19), message];
    if (screen === 'log-screen') renderLog();
  }

  function later(token, ms, callback) {
    setTimeout(() => { if (token === generation) callback(); }, ms);
  }

  function connect(failure = null) {
    if (busy() || status.dataset.state === 'connected') return;
    const token = ++generation;
    const tunnel = () => {
      change('connecting');
      record('Подключение к WARP');
      later(token, 1100, () => {
        if (failure === 'connection') {
          change('failed', 'Истекло время ожидания. Проверь подключение к сети и повтори попытку.');
          record('Демо: превышено время ожидания WARP.');
        } else {
          change('connected');
          record('Системный туннель подключён');
        }
      });
    };
    if (profile) {
      tunnel();
    } else {
      change('processing');
      record('Подготовка профиля');
      later(token, 900, () => {
        if (failure === 'profile') {
          change('failed', 'Не удалось подготовить профиль WARP. Проверь доступ к интернету и повтори попытку.');
          record('Демо: не удалось подготовить профиль WARP.');
          return;
        }
        profile = true;
        record('Профиль готов');
        tunnel();
      });
    }
  }

  function disconnect() {
    if (status.dataset.state !== 'connected') return;
    const token = ++generation;
    change('disconnecting');
    later(token, 600, () => { change('disconnected'); record('Туннель остановлен'); });
  }

  function reset(prepared, failure) {
    ++generation;
    profile = prepared;
    events = [];
    output.hidden = true;
    change('disconnected');
    connect(failure);
  }

  function show(text) {
    output.textContent = text;
    output.hidden = false;
    updateNotice();
  }

  function updateNotice() {
    get('notice').hidden = get('detail').hidden && output.hidden;
  }

  function renderLog() {
    const log = get('log');
    const following = log.scrollHeight - log.clientHeight - log.scrollTop <= 3;
    log.textContent = events.join('\n');
    if (following) log.scrollTop = log.scrollHeight;
  }

  function openScreen(next) {
    screen = next;
    for (const id of ['main', 'log-screen', 'rule-screen', 'help-screen']) get(id).hidden = id !== next;
    if (next === 'log-screen') {
      renderLog();
      get('log').scrollTop = get('log').scrollHeight;
      get('log').focus();
    } else if (next === 'rule-screen') {
      get('editor').focus();
    } else if (next === 'help-screen') {
      get('help').scrollTop = 0;
      get('help').focus();
    } else {
      input.focus();
    }
  }

  function renderMenu() {
    choices = menuOpen ? commands.filter(([name]) =>
      name.startsWith(input.value) && (!name.startsWith('/ui ') || input.value.startsWith('/ui ')) &&
      !(name === '/connect' && (busy() || status.dataset.state === 'connected')) &&
      !(name === '/disconnect' && status.dataset.state !== 'connected')
    ) : [];
    selection = Math.min(selection, Math.max(0, choices.length - 1));
    const menu = get('menu');
    get('menu-area').hidden = choices.length === 0;
    input.setAttribute('aria-expanded', String(choices.length > 0));
    if (choices.length) {
      input.setAttribute('aria-activedescendant', 'demo-option-' + selection);
    } else {
      input.removeAttribute('aria-activedescendant');
    }
    menu.replaceChildren(...choices.map(([name, detail], index) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.id = 'demo-option-' + index;
      button.setAttribute('role', 'option');
      button.setAttribute('aria-selected', String(index === selection));
      button.tabIndex = -1;
      const command = document.createElement('span');
      const description = document.createElement('small');
      command.textContent = name;
      description.textContent = name === '/connect' && status.dataset.state === 'failed' ? 'Повторить подключение' : detail;
      button.append(command, description);
      button.onpointerdown = event => event.preventDefault();
      button.onclick = () => { input.focus(); execute(name); };
      return button;
    }));
    if (choices.length) {
      const selected = menu.children[selection];
      if (selected.offsetTop < menu.offsetTop + menu.scrollTop) {
        menu.scrollTop = selected.offsetTop - menu.offsetTop;
      } else if (selected.offsetTop + selected.offsetHeight > menu.offsetTop + menu.scrollTop + menu.clientHeight) {
        menu.scrollTop = selected.offsetTop + selected.offsetHeight - menu.offsetTop - menu.clientHeight;
      }
    }
  }

  function execute(command) {
    menuOpen = false;
    input.value = '';
    output.hidden = true;
    updateNotice();
    if (commands.some(([name]) => name === command) && history.at(-1) !== command) history.push(command);
    historyIndex = history.length;
    switch (command) {
      case '/connect': connect(); break;
      case '/disconnect': disconnect(); break;
      case '/logs': openScreen('log-screen'); break;
      case '/rules': openScreen('rule-screen'); break;
      case '/help': openScreen('help-screen'); break;
      case '/puff': get('phrase').hidden = false; get('phrase').textContent = puff.easterEgg; break;
      case '/': input.value = '/'; menuOpen = true; break;
      case '/autorun on':
      case '/autorun off': autorun = command.endsWith(' on');
        // Falls through to the current simulated setting.
      case '/autorun': show('Автоподключение в демо ' + (autorun ? 'включено.' : 'выключено.')); break;
      case '/ui': show('/ui theme auto|light|dark · /ui motion on|off · /ui phrases on|off'); break;
      case '/exit':
        show(status.dataset.state === 'connected'
          ? 'Интерфейс закрыт. Туннель продолжает работать. Нажми «Открыть снова».'
          : 'Интерфейс закрыт. Нажми «Открыть снова».');
        break;
      case '': break;
      default:
        if (command.startsWith('/ui ') && commands.some(([name]) => name === command)) {
          const [, setting, value] = command.split(' ');
          if (setting === 'theme') terminal.dataset.theme = value;
          if (setting === 'motion') animatePuff = value === 'on';
          if (setting === 'phrases') {
            showPhrases = value === 'on';
            get('phrase').hidden = !showPhrases;
          }
          animate();
          show('Оформление обновлено в демо.');
        } else {
          show('Неизвестная команда. Введи /help.');
        }
    }
    renderMenu();
  }

  function saveRules() {
    savedRules = get('editor').value;
    get('rule-notice').textContent = 'Сохранено в демо. Правила не действуют в Full WARP.';
  }

  function startScenario(prepared, failure) {
    openScreen('main');
    reset(prepared, failure);
  }

  get('first').onclick = () => startScenario(false, null);
  get('profile-failure').onclick = () => startScenario(false, 'profile');
  get('failure').onclick = () => startScenario(true, 'connection');
  get('retry').onclick = () => { openScreen('main'); connect(); };
  get('stop').onclick = () => { openScreen('main'); disconnect(); };
  status.onclick = () => status.dataset.state === 'connected' ? disconnect() : connect();
  get('notice-connect').onclick = () => execute('/connect');
  get('notice-logs').onclick = () => execute('/logs');
  get('reopen').onclick = () => {
    openScreen('main');
    updateRuleNotice();
    show(status.dataset.state === 'connected'
      ? 'Openwe открыт снова. Туннель уже активен.'
      : 'Openwe открыт снова.');
  };
  const updateRuleNotice = () => {
    get('rule-notice').textContent = get('editor').value === savedRules
      ? 'Черновик совпадает с сохранённым набором.' : 'Черновик изменён.';
  };
  get('save').onclick = saveRules;
  get('editor').addEventListener('input', updateRuleNotice);
  document.querySelectorAll('[data-demo-back]').forEach(button => {
    button.onclick = () => openScreen('main');
  });
  get('main').closest('.terminal').addEventListener('keydown', event => {
    if (screen !== 'main' && event.key === 'Escape') {
      event.preventDefault();
      openScreen('main');
    } else if (screen === 'rule-screen' && (event.key === 'F5' ||
      ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's'))) {
      event.preventDefault();
      saveRules();
    }
  });
  input.addEventListener('input', () => {
    menuOpen = input.value.startsWith('/');
    selection = 0;
    renderMenu();
  });
  input.addEventListener('keydown', event => {
    if (event.key === 'Escape') {
      menuOpen = false;
      output.hidden = true;
      updateNotice();
      renderMenu();
    } else if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
      event.preventDefault();
      const step = event.key === 'ArrowUp' ? -1 : 1;
      if (choices.length) {
        selection = (selection + step + choices.length) % choices.length;
        renderMenu();
      } else {
        historyIndex = Math.max(0, Math.min(history.length, historyIndex + step));
        input.value = history[historyIndex] || '';
      }
    } else if (event.key === 'Tab' && choices.length) {
      event.preventDefault();
      input.value = choices[selection][0];
      menuOpen = false;
      renderMenu();
    } else if (event.key === 'Enter') {
      const raw = input.value.trim();
      const exact = commands.some(([name]) => name === raw) || raw === '/puff';
      execute(!exact && choices.length ? choices[selection][0] : raw);
    }
  });
  motion.addEventListener('change', animate);
  document.addEventListener('visibilitychange', animate);
  record('Системный туннель подключён');
  change('connected');
})();
