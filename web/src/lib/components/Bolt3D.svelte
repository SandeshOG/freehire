<script lang="ts">
  import { onMount } from 'svelte';

  // CareerSpark's hero bolt: a Three.js extruded lightning bolt in brand yellow.
  // CSS animations only for the page around it — no GSAP. Light on purpose:
  // three.js loads lazily (code-split, never blocks first paint), the loop pauses
  // when the hero scrolls off-screen, pixel ratio is capped, and reduced-motion
  // renders one static frame instead of animating.
  let { class: className = '' }: { class?: string } = $props();

  let host: HTMLDivElement | undefined = $state();

  onMount(() => {
    if (!host) return;
    let raf = 0;
    let disposed = false;
    let renderer: import('three').WebGLRenderer | null = null;
    let observer: IntersectionObserver | null = null;
    let resizer: ResizeObserver | null = null;

    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    void (async () => {
      const THREE = await import('three');
      if (disposed || !host) return;

      // Bolt outline, normalized around the origin (geometry.center() finishes it).
      const shape = new THREE.Shape();
      shape.moveTo(0.5, 1.0);
      shape.lineTo(0.8, 1.0);
      shape.lineTo(0.45, 0.15);
      shape.lineTo(0.7, 0.15);
      shape.lineTo(0.2, -1.0);
      shape.lineTo(0.35, -0.15);
      shape.lineTo(0.1, -0.15);
      shape.lineTo(0.4, 0.7);
      shape.closePath();

      const geometry = new THREE.ExtrudeGeometry(shape, {
        depth: 0.22,
        bevelEnabled: true,
        bevelThickness: 0.03,
        bevelSize: 0.03,
        bevelSegments: 1,
      });
      geometry.center();
      const material = new THREE.MeshStandardMaterial({
        color: 0xfacc15,
        metalness: 0.25,
        roughness: 0.35,
        emissive: 0x332200,
      });
      const bolt = new THREE.Mesh(geometry, material);
      bolt.rotation.x = 0.12;

      const scene = new THREE.Scene();
      scene.add(new THREE.AmbientLight(0xffffff, 0.9));
      const key = new THREE.DirectionalLight(0xffffff, 1.6);
      key.position.set(2, 3, 4);
      scene.add(key);
      scene.add(bolt);

      const camera = new THREE.PerspectiveCamera(35, 1, 0.1, 20);
      camera.position.z = 4.2;

      renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true });
      renderer.setPixelRatio(Math.min(window.devicePixelRatio, 1.5));
      host.appendChild(renderer.domElement);

      const resize = () => {
        if (!host || !renderer) return;
        const w = host.clientWidth;
        const h = host.clientHeight;
        if (w === 0 || h === 0) return;
        renderer.setSize(w, h, false);
        camera.aspect = w / h;
        camera.updateProjectionMatrix();
      };
      resize();
      resizer = new ResizeObserver(resize);
      resizer.observe(host);

      let visible = true;
      observer = new IntersectionObserver(([entry]) => {
        if (!entry) return;
        visible = entry.isIntersecting;
        if (visible && !reduced) tick(performance.now());
      });
      observer.observe(host);

      // One slow sway, not a spin: the bolt reads as a mark, not a loading toy.
      const tick = (t: number) => {
        if (disposed || !visible || !renderer) return;
        bolt.rotation.y = Math.sin(t * 0.00045) * 0.55;
        bolt.position.y = Math.sin(t * 0.0008) * 0.06;
        renderer.render(scene, camera);
        raf = requestAnimationFrame(tick);
      };
      if (reduced) {
        bolt.rotation.y = 0.35;
        renderer.render(scene, camera);
      } else {
        raf = requestAnimationFrame(tick);
      }
    })();

    return () => {
      disposed = true;
      cancelAnimationFrame(raf);
      observer?.disconnect();
      resizer?.disconnect();
      renderer?.dispose();
      renderer?.domElement.remove();
    };
  });
</script>

<!-- Decorative: the hero copy beside it carries the meaning. -->
<div bind:this={host} class={['pointer-events-none', className]} aria-hidden="true"></div>
