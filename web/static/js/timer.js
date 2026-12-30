/* static/js/timer.js */

document.addEventListener('DOMContentLoaded', () => {
    let timer;
    let timeLeft = 0;

    const startButton = document.getElementById('startButton');
    const timeInput = document.getElementById('timeInput');
    const timerElement = document.getElementById('timer');
    const beepSound = document.getElementById('beepSound');

    function formatTime(seconds) {
        const minutes = Math.floor(seconds / 60);
        const remainingSeconds = seconds % 60;
        return `${String(minutes).padStart(2, '0')}:${String(remainingSeconds).padStart(2, '0')}`;
    }

    function updateTimer() {
        timerElement.textContent = formatTime(timeLeft);
        if (timeLeft > 0) {
            timeLeft--;
        } else {
            clearInterval(timer);
            
            // Visual cue instead of a jarring alert
            timerElement.style.color = '#dc3545'; // Turns the text red
            
            // Play the sound gracefully
            if (beepSound) {
                beepSound.play().catch(e => console.log("Audio play blocked by browser:", e));
            }
        }
    }

    if (startButton) {
        startButton.addEventListener('click', () => {
            clearInterval(timer);
            timerElement.style.color = ''; // Reset color back to normal
            
            const timeInputValue = parseInt(timeInput.value, 10);
            timeLeft = isNaN(timeInputValue) || timeInputValue <= 0 ? 90 : timeInputValue;
            
            updateTimer(); // Call once immediately to show the starting time
            timer = setInterval(updateTimer, 1000);
        });
    }
});
