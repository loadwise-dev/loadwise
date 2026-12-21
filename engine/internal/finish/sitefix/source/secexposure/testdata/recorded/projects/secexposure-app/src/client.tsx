import DOMPurify from 'dompurify';

export function renderHtml(el: HTMLElement, html: string) {
  el.innerHTML = html;
  window.postMessage({ html }, '*');
  return <div dangerouslySetInnerHTML={{ __html: html }} />;
}

export function usePurify(html: string) {
  return DOMPurify.sanitize(html);
}
