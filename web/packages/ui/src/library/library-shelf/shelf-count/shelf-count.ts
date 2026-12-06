const count = (n: number) => n.toLocaleString("en-US");
const titlesWord = (n: number) => (n === 1 ? "1 title" : `${count(n)} titles`);

export { count, titlesWord };
