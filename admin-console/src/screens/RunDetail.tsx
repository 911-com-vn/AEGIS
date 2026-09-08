import { useParams } from 'react-router-dom';

export default function RunDetail() {
  const { id } = useParams();
  return (
    <>
      <h1 className="text-2xl font-semibold">Run detail</h1>
      <p className="text-muted-foreground mt-2">
        Run ID: <code>{id}</code>
      </p>
    </>
  );
}
