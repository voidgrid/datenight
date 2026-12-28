FROM python:3.14-slim

WORKDIR /app

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY app.py .
COPY templates/ templates/
COPY static/css/ static/css/
COPY static/js/ static/js/
COPY static/sounds/ static/sounds/

# Images are not baked into the image - they're bind-mounted at runtime
# (see docker-compose.yaml) so they can be swapped without a rebuild.
RUN mkdir -p static/images

EXPOSE 9150

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
    CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:9150/healthz', timeout=2)" || exit 1

CMD ["gunicorn", "--bind", "0.0.0.0:9150", "app:app"]
