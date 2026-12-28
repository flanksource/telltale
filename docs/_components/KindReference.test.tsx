import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { readdirSync, readFileSync } from 'node:fs';
import catalog from '../_data/kinds.json';
import { KindReference, examples } from './KindReference';

const docs = `${import.meta.dirname}/..`;
const traces = `${docs}/traces`;
const pages = readdirSync(traces).filter((file) => file.endsWith('.mdx')).map((file) => file.replace('.mdx', ''));

describe('trace kind pages', () => {
  it.each(pages)('%s shows its reference and a sample with real fields', (kind) => {
    expect(renderToStaticMarkup(<KindReference kind={kind} />)).toContain('Example output');
    expect(catalog.find(({ name }) => name === kind)?.columns.map(({ name }) => name))
      .toEqual(expect.arrayContaining(Object.keys(examples[kind])));
  });

  it('have an example of a record for every kind', () => {
    expect(catalog.map(({ name }) => name).filter((kind) => pages.includes(kind) && !examples[kind])).toEqual([]);
  });

  it('are all in the sidebar, and every kind is in the table', () => {
    const sidebar = readFileSync(`${docs}/rspress.config.ts`, 'utf8');
    expect(pages.filter((kind) => !sidebar.includes(`'${kind}'`))).toEqual([]);
    const table = readFileSync(`${traces}/index.md`, 'utf8');
    expect(catalog.map(({ name }) => name).filter((name) => !table.includes(`| [${name}](`))).toEqual([]);
  });
});

describe('trace kind enum choices', () => {
  it('renders the unified process identity and both named result schemas', () => {
    const html = renderToStaticMarkup(<KindReference kind="process" />);
    expect(html).toContain('process_facets');
    expect(html).toContain('process_metrics');
    expect(html).toContain('<code>rssBytes</code>');
    expect(html).toContain('server');
  });

  it('lists defaults first in bold without repeating options in details', () => {
    const html = renderToStaticMarkup(<KindReference kind="http" />);
    expect(html).not.toContain('Allowed values');
    expect(html).not.toContain('(one of connect, mitm)');
    expect(html).toMatch(/<td><code>--mode<\/code><\/td><td>[^<]*<strong>connect<\/strong> \| mitm<\/td>/);
    expect(html).toContain('<td><code>mode</code></td><td><strong>connect</strong> | mitm</td>');
    expect(html).toContain('<td><code>--bodies</code> <span class="kind-type">string</span></td>');
    const profile = renderToStaticMarkup(<KindReference kind="goprof" />);
    expect(profile).toContain('<strong>heap</strong> | cpu | allocs | mutex | block | goroutine');
  });

  it('puts a kind\'s own flags before those of every capture', () => {
    const html = renderToStaticMarkup(<KindReference kind="jms_top" />);
    const [own, shared] = html.split('Options of every capture');
    expect(own).toContain('--destinations');
    expect(own).toContain('--seam');
    expect(own).not.toContain('--csv');
    expect(shared).toContain('--csv');
  });

  it('marks required flags and parameters with an accessible asterisk', () => {
    const html = renderToStaticMarkup(<KindReference kind="sql_deadlock" />);
    expect(html).toContain('<code>--connection</code><span class="kind-required" aria-label="required">*</span>');
    expect(html).toContain('<code>connection</code><span class="kind-required" aria-label="required">*</span>');
  });
});
