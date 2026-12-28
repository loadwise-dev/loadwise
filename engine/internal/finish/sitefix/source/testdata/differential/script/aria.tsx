import React from 'react';

export function Panel({ label }: { label: string }) {
  return (
    <section>
      <div aria-lable={label} role="buton">Résumé 🎉</div>
      <div aria-hiden="true" role='tabpanell'>x</div>
      <span role="naviagtion" aria-labelledby="a" aria-labeledby="b">y</span>
      <div role="lst" aria-requird>z</div>
      <Custom aria-lable="no" role="buton" />
      <div {...props} aria-lable="spread">s</div>
      <div aria-lable="one" aria-lable="two">dup</div>
      <div role={"butto"} data-x="1">expr</div>
      <div role="BUTON">upper</div>
      <button onClick={() => {}}>Click</button>
      <button>Plain</button>
    </section>
  );
}

const props = {};
function Custom(_: object) {
  return null;
}
