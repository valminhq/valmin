/** An attachment that scrolls its element into view once, as little as it takes, inside any
 * scrolling box that holds it. */
export function reveal(el: HTMLElement): void {
	el.scrollIntoView?.({ block: 'nearest', behavior: 'smooth' });
}
