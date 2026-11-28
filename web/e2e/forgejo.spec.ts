import { once } from 'node:events';
import { createServer } from 'node:http';
import { expect, setUp, test } from './fixtures';

const repository = { full_name: 'kevin/whatnow', name: 'whatnow' };
const issues = [
	{ number: 26, title: 'Pick issues', body: '## Details', html_url: 'https://forge.example/kevin/whatnow/issues/26', repository },
	{ number: 27, title: 'Fix a bug', body: null, html_url: 'https://forge.example/kevin/whatnow/issues/27', repository }
];

test('Forgejo issues can be added or skipped in the morning and stay out of the next pull', async ({ page, request }) => {
	const server = createServer((req, res) => {
		const url = new URL(req.url ?? '/', 'http://127.0.0.1');
		res.setHeader('Content-Type', 'application/json');
		if (url.pathname === '/api/v1/user') {
			res.end(JSON.stringify({ login: 'kevin' }));
		} else if (url.pathname === '/api/v1/repos/issues/search' && url.searchParams.get('owner') === 'kevin') {
			res.end(JSON.stringify(issues));
		} else {
			res.writeHead(404).end();
		}
	});
	await once(server.listen(0, '127.0.0.1'), 'listening');
	try {
		const address = server.address();
		if (!address || typeof address === 'string') throw new Error('Forgejo fake did not bind to a TCP port');
		const host = `127.0.0.1:${address.port}`;
		await setUp(request);

		await page.goto('/settings/integrations');
		const card = page.locator('.card', { hasText: 'Forgejo' });
		await card.getByRole('button', { name: /Forgejo/ }).click();
		await card.getByLabel('Address').fill(`http://${host}`);
		await card.getByLabel('Access token').fill('forgejo-e2e');
		await card.getByRole('button', { name: 'Save' }).click();
		await card.getByRole('switch').check();
		await expect(card.getByRole('button', { name: 'Pull', exact: true })).toBeEnabled();

		await page.goto('/morning');
		const chip = page.getByRole('button', { name: '↻ Forgejo' });
		await chip.click();
		await expect(page.getByText(`${host} · 2`)).toBeVisible();
		const skip = page.getByRole('button', { name: 'Skip kevin/whatnow#27' });
		await skip.click();
		await expect(skip).toHaveCount(0);
		await page.getByRole('checkbox', { name: 'Pick kevin/whatnow#26' }).check();
		await page.getByRole('button', { name: 'Add 1' }).click();
		await expect(page.getByText('Added 1.')).toBeVisible();

		await chip.click();
		await expect(page.getByText(`Nothing new in ${host}.`)).toBeVisible();
	} finally {
		server.close();
	}
});
