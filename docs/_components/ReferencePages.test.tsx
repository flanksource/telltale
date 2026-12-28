import { describe, expect, it } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'node:fs';

const docs = `${import.meta.dirname}/..`;
const crds = readdirSync(`${docs}/../crds`).map((file) => /^ {4}kind: (\w+)$/m.exec(readFileSync(`${docs}/../crds/${file}`, 'utf8'))?.[1]);
const resources = crds.map((kind) => `/reference/resources/${kind?.toLowerCase()}`);
const read = (route: string) => readFileSync(`${docs}${route}.mdx`, 'utf8');

describe('generated reference pages', () => {
  it('has one for each CRD, and all are in the sidebar', () => {
    expect(readdirSync(`${docs}/reference/resources`).map((file) => `/reference/resources/${file.replace('.mdx', '')}`).sort()).toEqual([...resources].sort());
    const sidebar = readFileSync(`${docs}/rspress.config.ts`, 'utf8');
    expect(['/reference/cli', ...resources].filter((route) => !sidebar.includes(`link: '${route}'`))).toEqual([]);
  });

  it('links each trace kind of the command line to a page', () => {
    const kinds = [...read('/reference/cli').matchAll(/\]\(\/traces\/(\w+)\)/g)].map(([, kind]) => kind);
    expect(kinds.length).toBeGreaterThan(20);
    expect(kinds.filter((kind) => !existsSync(`${docs}/traces/${kind}.mdx`))).toEqual([]);
  });

  it.each(['/reference/cli', ...resources])('%s has its own anchor for every heading', (route) => {
    const headings = [...read(route).replace(/^```[\s\S]*?^```/gm, '').matchAll(/^#+ (.+)$/gm)]
      .map(([, text]) => text.toLowerCase().replace(/[^\w\- ]/g, '').replaceAll(' ', '-'));
    expect(headings.filter((anchor, index) => headings.indexOf(anchor) !== index)).toEqual([]);
  });
});
