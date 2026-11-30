import { createServer } from 'node:http';
import { githubAddr as addr } from '../playwright.config';
import { expect, setUp, test } from './fixtures';

// A fake GitHub answering GraphQL on a loopback port. Its project holds two open issues of
// kevin/whatnow, closed says which of them is closed now, and auth is every token it was given.
const host = `http://${addr.host}:${addr.port}`;
const closed = new Set<number>();
const auth: (string | undefined)[] = [];
const server = createServer((req, res) => {
	auth.push(req.headers.authorization);
	let body = '';
	req.on('data', (chunk) => (body += chunk));
	req.on('end', () => {
		res.setHeader('Content-Type', 'application/json');
		const { query } = JSON.parse(body) as { query: string };
		if (query.includes('projectV2')) {
			res.end(project);
		} else {
			// Answer each lookup, "t0:issue(number:26){state}", with the issue's state.
			const states = [...query.matchAll(/(t\d+):\w+\(number:(\d+)\)\{state\}/g)].map((m) => [
				m[1],
				{ state: closed.has(Number(m[2])) ? 'CLOSED' : 'OPEN' }
			]);
			res.end(JSON.stringify({ data: { r0: Object.fromEntries(states) } }));
		}
	});
});

// One page of the fake project: two open issues, each with the fields a board adds.
const issue = (n: number, title: string, status: string) => ({
	id: `i${n}`,
	type: 'ISSUE',
	isArchived: false,
	fieldValues: {
		totalCount: 4,
		nodes: [
			{ __typename: 'ProjectV2ItemFieldTextValue', text: title, field: { name: 'Title' } },
			{ __typename: 'ProjectV2ItemFieldSingleSelectValue', name: status, field: { name: 'Status' } },
			{ __typename: 'ProjectV2ItemFieldTextValue', text: 'morning', field: { name: 'Portfolio ID' } }
		]
	},
	content: {
		__typename: 'Issue',
		number: n,
		title,
		body: '## Details',
		state: 'OPEN',
		url: `${host}/kevin/whatnow/issues/${n}`,
		repository: { nameWithOwner: 'kevin/whatnow' }
	}
});
const project = JSON.stringify({
	data: {
		user: {
			projectV2: {
				title: 'Team board',
				url: 'https://github.com/users/kevin/projects/8',
				closed: false,
				items: { totalCount: 2, pageInfo: { hasNextPage: false, endCursor: 'c2' }, nodes: [issue(26, 'Pick issues', 'Planned'), issue(27, 'Fix a bug', 'Blocked')] }
			}
		}
	}
});

test('GitHub tickets are picked in the morning, and closing one marks its task done', async ({ page, request }) => {
	await new Promise<void>((resolve) => server.listen(addr.port, addr.host, resolve));
	try {
		await setUp(request);

		await page.goto('/settings/integrations');
		const card = page.locator('.card', { hasText: 'GitHub' });
		await card.getByRole('button', { name: /GitHub/ }).click();
		// Anchored: the token's help says "projects" too.
		await card.getByLabel(/^Project/).fill('https://github.com/users/kevin/projects/8');
		await card.getByLabel('Access token').fill('github-e2e');
		await card.getByRole('button', { name: 'Save' }).click();
		await card.getByRole('switch').check();
		await expect(card.getByRole('button', { name: 'Pull', exact: true })).toBeEnabled();

		await page.goto('/morning');
		const chip = page.getByRole('button', { name: '↻ GitHub' });
		await chip.click();
		await expect(page.getByText('Team board · 2')).toBeVisible();
		await page.getByRole('checkbox', { name: 'Pick kevin/whatnow#26' }).check();
		await page.getByRole('button', { name: 'Add 1' }).click();
		await expect(page.getByText('Added 1.')).toBeVisible();

		// The ticket is still open: the next pull offers the other one and changes nothing.
		await chip.click();
		await expect(page.getByText('Team board · 1')).toBeVisible();

		// GitHub closes the ticket: the next pull marks its task done.
		closed.add(26);
		await chip.click();
		await expect(page.getByText('Marked 1 as done — its ticket is closed.')).toBeVisible();
		const tasks: { title: string; status: string }[] = await (await request.get('/api/v1/tasks')).json();
		expect(tasks.map((t) => [t.title, t.status])).toEqual([['whatnow#26 Pick issues', 'done']]);

		// GitHub opens it again: it's offered past its done task.
		closed.delete(26);
		await chip.click();
		await expect(page.getByRole('checkbox', { name: 'Pick kevin/whatnow#26' })).toBeVisible();

		expect(auth.length).toBeGreaterThan(0);
		expect(auth.every((a) => a === 'Bearer github-e2e')).toBe(true);
	} finally {
		server.close();
	}
});
