/* Signs in with a passkey, and adds one. The browser asks for the finger, face or PIN. */
const form = document.querySelector('form[data-passkey]'), say = document.getElementById('passkey-say');
const text = b => btoa(String.fromCharCode(...new Uint8Array(b))).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
const bytes = s => Uint8Array.from(atob(s.replaceAll('-', '+').replaceAll('_', '/')), c => c.charCodeAt(0));
const post = async (path, data = {}) => {
  const r = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
  const out = await r.json().catch(() => ({ error: 'The sign-in did not answer. Try again in a minute.' }));
  if (!r.ok) throw new Error(out.error);
  return out;
};
if (form && window.PublicKeyCredential) {
  form.hidden = false;
  form.addEventListener('submit', async e => {
    e.preventDefault();
    const button = form.querySelector('button'), get = name => form.elements[name]?.value ?? '';
    button.disabled = true; say.textContent = ''; say.hidden = true;
    try {
      if (form.dataset.passkey === 'signin') {
        const ask = await post('/passkey/start');
        const c = await navigator.credentials.get({ publicKey: { ...ask, challenge: bytes(ask.challenge) } });
        const { next } = await post('/passkey/signin', { id: text(c.rawId), client_data: text(c.response.clientDataJSON), auth_data: text(c.response.authenticatorData), signature: text(c.response.signature), next: get('next') });
        location.assign(next);
        return;
      }
      const ask = await post('/account/passkey/start', { code: get('code') });
      const c = await navigator.credentials.create({ publicKey: { ...ask, challenge: bytes(ask.challenge), user: { ...ask.user, id: bytes(ask.user.id) }, excludeCredentials: ask.excludeCredentials.map(k => ({ ...k, id: bytes(k.id) })) } });
      const key = c.response.getPublicKey?.();
      if (!key) throw new Error('This browser cannot save a passkey here. Try a newer one.');
      await post('/account/passkey', { client_data: text(c.response.clientDataJSON), auth_data: text(c.response.getAuthenticatorData()), public_key: text(key), label: get('label') });
      location.assign('/account?done=passkey');
    } catch (x) {
      say.textContent = x.name === 'NotAllowedError' ? 'Nothing was done. It was closed, or it took too long.' : x.name === 'InvalidStateError' ? 'This device already has a passkey for you.' : x.message;
      say.hidden = false; button.disabled = false;
    }
  });
}
