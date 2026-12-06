import assert from 'node:assert/strict';
import { test } from 'node:test';
import { toHTML } from '../src/gridView.ts';

const columns = [{ name: 'id' }, { name: 'note' }];

test('an HTML table has a header row and one body row per record', () => {
  assert.equal(
    toHTML(columns, [
      [1, 'a'],
      [2, null],
    ]),
    [
      '<table>',
      '<thead><tr><th>id</th><th>note</th></tr></thead>',
      '<tbody>',
      '<tr><td>1</td><td>a</td></tr>',
      '<tr><td>2</td><td></td></tr>',
      '</tbody>',
      '</table>',
    ].join('\n'),
  );
});

test('an export with no rows still has a header to paste', () => {
  assert.equal(
    toHTML(columns, []),
    '<table>\n<thead><tr><th>id</th><th>note</th></tr></thead>\n<tbody>\n</tbody>\n</table>',
  );
});

// The point of the export: a value that carries markup must arrive as text.
// An unescaped cell would turn a stored "<script>" into a live one.
test('markup in a cell or a column name cannot become an element', () => {
  assert.equal(
    toHTML([{ name: '<b>name</b>' }], [['<script>alert(1)</script>']]),
    '<table>\n<thead><tr><th>&lt;b&gt;name&lt;/b&gt;</th></tr></thead>\n<tbody>\n<tr><td>&lt;script&gt;alert(1)&lt;/script&gt;</td></tr>\n</tbody>\n</table>',
  );
  assert.equal(
    toHTML([{ name: 'n' }], [['a & b "c" \'d\'']]),
    '<table>\n<thead><tr><th>n</th></tr></thead>\n<tbody>\n<tr><td>a &amp; b &quot;c&quot; &#39;d&#39;</td></tr>\n</tbody>\n</table>',
  );
});

test('a structured value is exported as the text the grid shows', () => {
  assert.equal(
    toHTML([{ name: 'j' }], [[{ a: 1 }]]),
    '<table>\n<thead><tr><th>j</th></tr></thead>\n<tbody>\n<tr><td>{&quot;a&quot;:1}</td></tr>\n</tbody>\n</table>',
  );
});
