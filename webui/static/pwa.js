/* Installable PWA shell and opt-in local notifications. No push server: state stays in this browser. */
'use strict';

(() => {
  const PREF = 'sparecycles.notifications';
  let installPrompt = null;
  let previous = null;
  let registration = null;

  const supported = 'serviceWorker' in navigator && 'Notification' in window;
  const enabled = () => supported && Notification.permission === 'granted' && localStorage.getItem(PREF) === 'on';

  async function register() {
    if (!('serviceWorker' in navigator)) return null;
    try {
      registration = await navigator.serviceWorker.register('sw.js', { scope: './', updateViaCache: 'none' });
      return registration;
    } catch (err) {
      console.warn('Spare Cycles service worker:', err);
      return null;
    }
  }

  async function notify(title, body, tag) {
    if (!enabled()) return;
    const reg = registration || await navigator.serviceWorker.ready.catch(() => null);
    if (!reg) return;
    await reg.showNotification(title, {
      body,
      tag: `sparecycles-${tag}`,
      icon: 'icon-192.png',
      badge: 'icon-192.png'
    });
  }

  function snapshot(state) {
    return {
      active: !!state.shift?.active,
      pieces: new Map((state.pieces || []).map(piece => [piece.id, piece.status]))
    };
  }

  function observe(state) {
    if (!state) return;
    const next = snapshot(state);
    if (!previous) {
      previous = next;
      return;
    }
    if (next.active !== previous.active) {
      notify(next.active ? 'Shift started' : 'Shift paused', next.active ? 'Spare Cycles is using your leftover AI time.' : 'No more work will start until the next shift.', 'shift');
    }
    for (const piece of state.pieces || []) {
      const before = previous.pieces.get(piece.id);
      if (before === piece.status) continue;
      if (['ready', 'sent', 'accepted'].includes(piece.status)) {
        notify('Piece finished', piece.title || 'A game-preservation piece passed verification.', `piece-${piece.id}`);
      } else if (['tricky', 'declined'].includes(piece.status)) {
        notify('Spare Cycles needs attention', piece.note || piece.title || 'A piece could not be completed.', `attention-${piece.id}`);
      }
    }
    previous = next;
  }

  async function enableNotifications() {
    if (!supported) return { ok: false, message: 'This browser does not support app notifications.' };
    const permission = await Notification.requestPermission();
    if (permission !== 'granted') {
      localStorage.removeItem(PREF);
      return { ok: false, message: permission === 'denied' ? 'Notifications are blocked in this browser.' : 'Notification permission was not granted.' };
    }
    localStorage.setItem(PREF, 'on');
    await notify('Notifications are on', 'Spare Cycles will tell you when shifts change or work needs attention.', 'enabled');
    return { ok: true, message: 'Notifications are on.' };
  }

  function disableNotifications() {
    localStorage.removeItem(PREF);
    return { ok: true, message: 'Notifications are off.' };
  }

  async function install() {
    if (!installPrompt) return { ok: false, message: 'Use your browser menu and choose “Install Spare Cycles” or “Add to Home Screen”.' };
    installPrompt.prompt();
    const result = await installPrompt.userChoice;
    installPrompt = null;
    return { ok: result.outcome === 'accepted', message: result.outcome === 'accepted' ? 'Spare Cycles installed.' : 'Install cancelled.' };
  }

  function status() {
    if (!supported) return { notifications: 'Unavailable', enabled: false, canInstall: !!installPrompt };
    const label = enabled() ? 'On' : Notification.permission === 'denied' ? 'Blocked by browser' : 'Off';
    return { notifications: label, enabled: enabled(), canInstall: !!installPrompt };
  }

  window.addEventListener('beforeinstallprompt', event => {
    event.preventDefault();
    installPrompt = event;
    window.dispatchEvent(new CustomEvent('sparecycles-pwa-change'));
  });
  window.addEventListener('appinstalled', () => {
    installPrompt = null;
    window.dispatchEvent(new CustomEvent('sparecycles-pwa-change'));
  });

  window.SpareCyclesPWA = { register, observe, enableNotifications, disableNotifications, install, status };
  register();
})();
