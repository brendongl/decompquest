/* Extension points. Feature files (demo.js, map.js, handin.js, report.js) register here and app.js calls them,
   so features stay in their own file. Loaded before app.js; helpers such as esc(), api() and S exist by the
   time any of these functions run. */
'use strict';
const DQ = {
  actions: {},                      // data-act name -> async (element, event) => {}
  slots: {},                        // slot name -> [fn(...args) => html string]
  on(name, fn) { (this.slots[name] = this.slots[name] || []).push(fn); },
  slot(name, ...args) { return (this.slots[name] || []).map(fn => fn(...args) || '').join(''); },
};
