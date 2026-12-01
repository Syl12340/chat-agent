import test from 'node:test';
import assert from 'node:assert/strict';
import {collectSources, sourceURL} from '../../web/sources.js';
test('source observations preserve revisions and distinguish snippets from fetched text', () => {
  const tools = [
    {name:'web_search',output:JSON.stringify({results:[{title:'A',url:'https://example.com/',snippet:'search only'}]})},
    ...[1,2].map(revision=>({name:'web_fetch',output:JSON.stringify({citation:`p1@${revision}`,page:{url:'https://example.com/',content:`version ${revision}`,page_id:'p1',revision}})})),
    {name:'web_open',error:'failed',output:JSON.stringify({url:'https://invalid.example',excerpt:'not valid'})},
    {name:'workspace_shell',output:JSON.stringify({url:'https://invalid.example',content:'not a source'})}
  ];
  const entries=collectSources(tools);
  assert.equal(entries.length,3);
  assert.equal(entries[0].kind,'search');
  assert.equal(entries[1].citation,'p1@1');
  assert.equal(entries[2].text,'version 2');
});
test('untrusted links cannot become script URLs or credential-bearing navigation', () => {
  for(const url of ['javascript:alert(1)','data:text/html,x','https://user:secret@example.com','/relative']) assert.equal(sourceURL(url),'');
  assert.equal(sourceURL('https://example.com/a'),'https://example.com/a');
});
